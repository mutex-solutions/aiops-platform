// SPDX-License-Identifier: Apache-2.0

package vet

import (
	"io"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// dialVet runs plugin vet on src as a file of the plugin id, "" for one with no manifest.
func dialVet(t *testing.T, id, imports, src string) error {
	t.Helper()
	d := t.TempDir()
	if id != "" {
		write(t, d, "plugins/a/plugin.yaml", "manifestVersion: \"1.0\"\nid: "+id+"\nversion: 0.1.0\n")
	}
	write(t, d, "plugins/a/internal/x/x.go", "package x\nimport ("+imports+")\n"+src+"\n")
	return PluginVet(io.Discard, []string{filepath.Join(d, "plugins")})
}

const (
	pgxPath        = `"github.com/jackc/pgx/v5"`
	kernelsidePath = `"github.com/mutex-solutions/aiops-platform/sdk/remote/kernelside"`
)

// Plugin code opens no connection and makes no HTTP client but through the dialer key: one
// refusal for each call (ADR-061 decision 38; 07-c4-plugin-sdk.md §8.1).
func TestDialRefused(t *testing.T) {
	for _, tc := range []struct{ name, imports, src, want string }{
		{"net.Dial", `"net"`, `func f() { net.Dial("tcp", "x:1") }`, "net.Dial"},
		{"net.DialTimeout", `"net"`, `func f() { net.DialTimeout("tcp", "x:1", 1) }`, "net.DialTimeout"},
		{"net.DialTCP", `"net"`, `func f() { net.DialTCP("tcp", nil, nil) }`, "net.DialTCP"},
		{"net.DialUDP", `"net"`, `func f() { net.DialUDP("udp", nil, nil) }`, "net.DialUDP"},
		{"net.DialIP", `"net"`, `func f() { net.DialIP("ip4:1", nil, nil) }`, "net.DialIP"},
		{"net.DialUnix", `"net"`, `func f() { net.DialUnix("unix", nil, nil) }`, "net.DialUnix"},
		{"net.Dialer", `"net"`, `func f() { var d net.Dialer; d.Dial("tcp", "x:1") }`, "net.Dialer"},
		{"a dial as a value", `n "net"`, `var _ = n.Dial`, "n.Dial"},
		{"tls.Dial", `"crypto/tls"`, `func f() { tls.Dial("tcp", "x:1", nil) }`, "tls.Dial"},
		{"tls.DialWithDialer", `"crypto/tls"`, `func f() { tls.DialWithDialer(nil, "tcp", "x:1", nil) }`, "tls.DialWithDialer"},
		{"tls.Dialer", `"crypto/tls"`, `func f() { _ = &tls.Dialer{} }`, "tls.Dialer"},
		{"an http.Client literal", `"net/http"`, `func f() { _ = &http.Client{} }`, "http.Client"},
		{"new(http.Client)", `"net/http"`, `func f() { _ = new(http.Client) }`, "http.Client"},
		{"an http.Client that is a value", `"net/http"`, `type T struct{ c http.Client }`, "http.Client"},
		{"a name for http.Client", `"net/http"`, `type C = http.Client`, "http.Client"},
		{"an http.Transport literal", `"net/http"`, `func f() { _ = &http.Transport{} }`, "http.Transport"},
		{"an http.Transport taken from a client", `"net/http"`, `func f(c *http.Client) { c.Transport.(*http.Transport).DialContext = nil }`, "http.Transport"},
		{"http.DefaultClient", `"net/http"`, `func f() { http.DefaultClient.Do(nil) }`, "http.DefaultClient"},
		{"http.DefaultTransport", `"net/http"`, `func f() { http.DefaultTransport.RoundTrip(nil) }`, "http.DefaultTransport"},
		{"http.Get", `"net/http"`, `func f() { http.Get("http://x") }`, "http.Get"},
		{"http.Head", `"net/http"`, `func f() { http.Head("http://x") }`, "http.Head"},
		{"http.Post", `"net/http"`, `func f() { http.Post("http://x", "", nil) }`, "http.Post"},
		{"http.PostForm", `"net/http"`, `func f() { http.PostForm("http://x", nil) }`, "http.PostForm"},
		{"httputil.ReverseProxy", `"net/http/httputil"`, `func f() { (&httputil.ReverseProxy{}).ServeHTTP(nil, nil) }`, "httputil.ReverseProxy"},
		{"httputil.NewSingleHostReverseProxy", `"net/http/httputil"`, `func f() { httputil.NewSingleHostReverseProxy(nil).ServeHTTP(nil, nil) }`, "httputil.NewSingleHostReverseProxy"},
		{"textproto.Dial", `"net/textproto"`, `func f() { textproto.Dial("tcp", "x:25") }`, "textproto.Dial"},
		{"smtp.Dial", `"net/smtp"`, `func f() { smtp.Dial("x:25") }`, "smtp.Dial"},
		{"smtp.SendMail", `"net/smtp"`, `func f() { smtp.SendMail("x:25", nil, "", nil, nil) }`, "smtp.SendMail"},
		{"rpc.DialHTTP", `"net/rpc"`, `func f() { rpc.DialHTTP("tcp", "x:1") }`, "rpc.DialHTTP"},
		{"jsonrpc.Dial", `"net/rpc/jsonrpc"`, `func f() { jsonrpc.Dial("tcp", "x:1") }`, "jsonrpc.Dial"},
		{"syslog.Dial", `"log/syslog"`, `func f() { syslog.Dial("udp", "x:514", 0, "") }`, "syslog.Dial"},
		{"syscall.Connect", `"syscall"`, `func f() { syscall.Connect(0, nil) }`, "syscall.Connect"},
		{"unix.Connect", `"golang.org/x/sys/unix"`, `func f() { unix.Connect(0, nil) }`, "unix.Connect"},
		{"pgx.Connect under the name of its package", pgxPath, `func f() { pgx.Connect(nil, "") }`, "pgx.Connect"},
		{"pgx.ConnectConfig", `db ` + pgxPath, `func f() { db.ConnectConfig(nil, nil) }`, "db.ConnectConfig"},
		{"pgconn.Connect", `"github.com/jackc/pgx/v5/pgconn"`, `func f() { pgconn.Connect(nil, "") }`, "pgconn.Connect"},
		{"pgxpool.New", `"github.com/jackc/pgx/v5/pgxpool"`, `func f() { pgxpool.New(nil, "") }`, "pgxpool.New"},
		{"pgxpool.NewWithConfig", `"github.com/jackc/pgx/v5/pgxpool"`, `func f() { pgxpool.NewWithConfig(nil, nil) }`, "pgxpool.NewWithConfig"},
		{"the dial of the remote protocol", kernelsidePath, `func f() { kernelside.Dial(nil, "", nil, nil) }`, "kernelside.Dial"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, id := range []string{"aiops/chat", "acme/dialer-guarded", ""} {
				err := dialVet(t, id, tc.imports, tc.src)
				if err == nil || !strings.Contains(err.Error(), "plugins/a/internal/x/x.go:3: "+tc.want+" dials or is an HTTP client") || !strings.Contains(err.Error(), docDial) {
					t.Errorf("for %q: want a refusal of %s, got %v", id, tc.want, err)
				}
			}
		})
	}
}

// What a consumer of dialer writes is no dial: the client that dialer.Client returns, the
// types and constants of net/http, a connection that another made, and a pool that a key
// provides.
func TestDialNotRefused(t *testing.T) {
	for _, tc := range []struct{ name, imports, src string }{
		{"the client of the definition", `"net/http"; dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"`,
			`type s struct{ c *http.Client }
func f(d dialer.Dialer) (*http.Client, error) { c := dialer.Client(d, 0); req, err := http.NewRequest(http.MethodGet, "", nil); c.Do(req); return c, err }`},
		{"mail over a connection of the dialer", `"net"; "net/smtp"`, `func f(c net.Conn) { smtp.NewClient(c, "x") }`},
		{"TLS over a connection of the dialer", `"net"; "crypto/tls"`, `func f(c net.Conn) { tls.Client(c, nil) }`},
		{"pgx on a transaction that a key gave", pgxPath + `; "github.com/jackc/pgx/v5/pgxpool"; "github.com/jackc/pgx/v5/pgconn"`,
			`func f(tx pgx.Tx, p *pgxpool.Pool, e *pgconn.ConnectError) error { return pgx.ErrNoRows }`},
		{"a method named Dial", "", `type T struct{}
func (T) Dial() {}
func f(t T) { t.Dial() }`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := dialVet(t, "aiops/chat", tc.imports, tc.src); err != nil {
				t.Error(err)
			}
		})
	}
}

// Each exception admits its call to one plugin and to no other (ADR-062 decision 14).
func TestDialExceptions(t *testing.T) {
	const client = `func f() { _ = &http.Client{Transport: &http.Transport{DialContext: (&net.Dialer{}).DialContext}} }`
	for _, tc := range []struct{ name, id, imports, src, other string }{
		{"the provider of dialer", "aiops/dialer-guarded", `"net"`, `func f() { _ = net.Dialer{} }`, `func f() { net.Dial("tcp", "x:1") }`},
		{"pgx in sql-postgres", "aiops/sql-postgres", `"github.com/jackc/pgx/v5/pgxpool"`, `func f() { pgxpool.NewWithConfig(nil, nil) }`, `func f() { pgxpool.New(nil, "") }`},
		{"pgx in sql-platform", "aiops/sql-platform", `"github.com/jackc/pgx/v5/pgxpool"`, `func f() { pgxpool.NewWithConfig(nil, nil) }`, `func f() { pgxpool.New(nil, "") }`},
		{"the S3 client", "aiops/blob-s3", `"net"; "net/http"`, client, `func f() { http.Get("x"); net.Dial("tcp", "x:1") }`},
		{"the clients of a registry and of the site", "aiops/operations", `"net"; "net/http"`, client + "\nvar _ = http.DefaultTransport", `func f() { http.Get("x"); net.DialUnix("unix", nil, nil) }`},
		{"the TLS dial of the remote protocol", "aiops/remote", kernelsidePath + `; "net"`, `func f() { kernelside.Dial(nil, "", nil, nil) }`, `func f() { net.Dial("tcp", "x:1") }`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := dialVet(t, tc.id, tc.imports, tc.src); err != nil {
				t.Error(err)
			}
			if err := dialVet(t, tc.id, tc.imports, tc.other); err == nil {
				t.Errorf("%s may make a dial that its entry does not name", tc.id)
			}
			for _, id := range []string{"aiops/other", "acme/" + strings.TrimPrefix(tc.id, "aiops/"), ""} {
				if err := dialVet(t, id, tc.imports, tc.src); err == nil {
					t.Errorf("the dial of %s is admitted for %q", tc.id, id)
				}
			}
		})
	}
}

// The list names what the plugins of this repository call and nothing more: with its entry
// taken away, each plugin is refused exactly the calls of the entry.
func TestDialListIsWhatThePluginsUse(t *testing.T) {
	whole := listenAllow
	defer func() { listenAllow = whole }()
	call := regexp.MustCompile(`: (\S+)\.(\w+) (?:dials|opens)`)
	for id, entry := range whole {
		listenAllow = maps.Clone(whole)
		delete(listenAllow, id)
		err := PluginVet(io.Discard, []string{filepath.Join("..", "..", "plugins", strings.TrimPrefix(id, "aiops/"))})
		got := map[string]bool{}
		if err != nil {
			for _, m := range call.FindAllStringSubmatch(err.Error(), -1) {
				got[m[1]+"."+m[2]] = true
			}
		}
		want := map[string]bool{}
		for _, e := range entry {
			want[e[strings.LastIndex(e, "/")+1:]] = true
		}
		if !maps.Equal(got, want) {
			t.Errorf("%s calls %q of its entry %q", id, slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
		}
	}
}
