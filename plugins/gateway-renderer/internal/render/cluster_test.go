// SPDX-License-Identifier: Apache-2.0

package render

import (
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0/conformance"
)

// volume is a directory that changes as the kubelet changes one of a ConfigMap or a Secret: each file
// is a link through ..data, which a rename points at the next version of all of them.
type volume struct {
	dir string
	n   int
}

func (v *volume) put(t *testing.T, files map[string][]byte) {
	t.Helper()
	v.n++
	next := filepath.Join(v.dir, "..v"+string(rune('0'+v.n)))
	if err := os.Mkdir(next, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(next, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
		if v.n == 1 {
			if err := os.Symlink(filepath.Join("..data", name), filepath.Join(v.dir, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	tmp := filepath.Join(v.dir, "..data_tmp")
	if err := os.Symlink(filepath.Base(next), tmp); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(v.dir, "..data")); err != nil {
		t.Fatal(err)
	}
}

// On a cluster the files come in a ConfigMap and the certificate in a Secret that a controller
// renews without telling. The proxy reads both when they change, with no restart, and the
// certificate with no new listener file (ADR-068 decisions 12 and 19). It holds no more
// connections than its memory was sized for (decision 17).
func TestTheVolumesOfACluster(t *testing.T) {
	bin := binary(t)
	in, _ := fixture(t)
	files, certs := &volume{dir: t.TempDir()}, &volume{dir: t.TempDir()}
	issue := func() (map[string][]byte, *x509.CertPool) {
		authority, dir, pool := conformance.NewAuthority(t), t.TempDir(), x509.NewCertPool()
		pool.AddCert(authority.Leaf)
		out := map[string][]byte{}
		putPair(t, filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key"), authority.Issue(t, "127.0.0.1", time.Hour))
		for _, name := range []string{"tls.crt", "tls.key"} {
			b, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			out[name] = b
		}
		return out, pool
	}
	client := func(pool *x509.CertPool) *http.Client {
		return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	}
	first, pool := issue()
	certs.put(t, first)
	in.Dir, in.Node, in.MaxConnections = files.dir, "gateway-test", 20
	in.Listeners = Listeners{Public: freeAddr(t), Internal: freeAddr(t), Cert: filepath.Join(certs.dir, "tls.crt"), Key: filepath.Join(certs.dir, "tls.key"), Watch: true}
	write := func() string {
		t.Helper()
		f, err := Render(in)
		if err != nil {
			t.Fatal(err)
		}
		files.put(t, map[string][]byte{BootstrapFile: f.Bootstrap, ListenerFile: f.Listener, ClusterFile: f.Cluster, SecretFile: f.Secret})
		return f.Version
	}
	version := write()
	p := &proxy{in: in, bin: bin, log: filepath.Join(t.TempDir(), "log"), done: make(chan struct{}), client: client(pool)}
	p.run(t)
	p.serves(t, version)

	in.Denylist = []string{"revoked"}
	p.serves(t, write()) // the ConfigMap changed

	second, pool := issue()
	certs.put(t, second) // and the Secret alone
	p.client = client(pool)
	version = p.version()
	p.eventually(t, "the renewed certificate", func() bool { p.client.CloseIdleConnections(); return p.version() != "" })
	if version != "" && version != p.version() {
		t.Errorf("the renewal changed the version of the listeners from %q to %q", version, p.version())
	}

	var open []net.Conn
	defer func() {
		for _, c := range open {
			_ = c.Close()
		}
	}()
	refused := 0
	for range 40 {
		c, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", in.Listeners.Public, &tls.Config{RootCAs: pool})
		if err != nil {
			refused++
			continue
		}
		open = append(open, c)
	}
	if len(open) > 20 || len(open) < 10 || refused == 0 {
		t.Errorf("a replica for 20 connections holds %d and refused %d", len(open), refused)
	}
}
