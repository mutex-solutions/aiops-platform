// SPDX-License-Identifier: Apache-2.0

// Package httpserver is the row http-server of aiops-base, the provider of http on net/http
// (ADR-064 decision 17; 03-c3-kernel.md:109). It opens the listeners of its role and keeps
// the route table. A request reaches the handler of a route once identities says who it is
// from, tenantMint has made the handle of that tenant, the gate http/request admits it and
// authz finds the permission of the route (ADR-066, the addition on P04).
//
// It needs tenants and authz in a sub-fiber: without them it runs and lets no request in.
package httpserver

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strconv"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"

	"github.com/mutex-solutions/aiops-platform/plugins/http-server/internal/core"
)

// ID is the plugin id.
const ID = "aiops/http-server"

// Config is the row config.
type Config struct {
	Listen Listen
	// TLS is the certificate of the edge listener, behind the gateway, which checks it
	// (ADR-068 decision 18). With none the listener is plain HTTP, on a loopback address
	// alone: client secrets and bootstrap tokens cross it.
	TLS TLS
	// InternalTLS is the certificate of the internal listener, which speaks TLS alone. With none the
	// row makes a self-signed one in memory at each start. Either is written with the port to
	// run/admin.json of the home, by which aiopsctl on the host finds the listener and knows it
	// (ADR-067 decision 10).
	InternalTLS TLS
}

// TLS is a certificate, with the chain that it needs, and its key: both PEM, and normally the
// references ${file:edge-cert} and ${file:edge-key}. Both are set or neither is.
type TLS struct {
	Cert string
	Key  string `title:"TLS private key" description:"PEM private key matching the listener certificate; only leave blank if the certificate is also blank." aiops:"secret"`
}

// Listen is the address of each listener as host:port. All three are set, since the row is
// one for every role; a role opens its own. The row logs the address that it opened, which
// is how a reader of port 0 learns it. The host %self is every address of the process, for what comes
// from the address that it dialled and for nothing else: listen.internal has it in a container of
// rootless Podman, whose port forwarder dials an address of any network of the container.
type Listen struct{ Public, Internal, Edge string }

func (l Listen) addresses() map[httpdef.Listener]string {
	return map[httpdef.Listener]string{httpdef.Public: l.Public, httpdef.Internal: l.Internal, httpdef.Edge: l.Edge}
}

// New returns the row.
func New() kernel.Plugin {
	server := core.New()
	return plugin.Define(plugin.Spec[Config]{
		ID: ID,
		Inject: []kernel.Dep{kernel.Need(composition.Key), kernel.Need(launch.CmdlineKey), kernel.Need(launch.ModuleTableKey),
			kernel.Need(launch.ReadyKey), kernel.Need(identities.Key), kernel.Need(tenants.MintKey), kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
		Provides: []kernel.AnyKey{httpdef.Key},
		Validate: func(cfg *Config) error {
			for l, addr := range cfg.Listen.addresses() {
				_, port, err := net.SplitHostPort(addr)
				if err == nil {
					_, err = strconv.ParseUint(port, 10, 16)
				}
				if err != nil {
					return fmt.Errorf("http-server: listen.%s is no host:port: %w", l, err)
				}
			}
			if host, _, _ := net.SplitHostPort(cfg.Listen.Edge); cfg.TLS == (TLS{}) && host != "localhost" && !net.ParseIP(host).IsLoopback() {
				return errors.New("http-server: listen.edge is no loopback address, so tls.cert and tls.key are needed")
			}
			if _, err := cfg.TLS.config("tls"); err != nil {
				return err
			}
			_, err := cfg.InternalTLS.config("internalTLS")
			return err
		},
		Apply: func(c *kernel.Context, cfg *Config) error {
			edge, err := cfg.TLS.config("tls")
			if err != nil {
				return err
			}
			internal, err := cfg.InternalTLS.config("internalTLS")
			if err == nil && internal == nil {
				internal, err = selfSigned()
			}
			if err != nil {
				return err
			}
			return server.Apply(c, cfg.Listen.addresses(), map[httpdef.Listener]*tls.Certificate{httpdef.Edge: edge, httpdef.Internal: internal})
		},
	})
}

// config is the certificate of a listener, nil for none. name is the field that has it. An error of
// the parser holds no part of the key.
func (t TLS) config(name string) (*tls.Certificate, error) {
	if t == (TLS{}) {
		return nil, nil
	}
	pair, err := tls.X509KeyPair([]byte(t.Cert), []byte(t.Key))
	if err != nil {
		return nil, fmt.Errorf("http-server: %[1]s.cert and %[1]s.key are no pair: %[2]w", name, err)
	}
	return &pair, nil
}

// selfSigned makes the certificate of an internal listener that a site gives none. Its clients
// compare it byte for byte, so nothing in it but its key says anything, and it outlives the process.
func selfSigned() (*tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("http-server: the certificate of the internal listener: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, fmt.Errorf("http-server: the certificate of the internal listener: %w", err)
	}
	now := time.Now()
	of := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "aiops internal listener"}, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(10, 0, 0),
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, of, of, key.Public(), key)
	if err != nil {
		return nil, fmt.Errorf("http-server: the certificate of the internal listener: %w", err)
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}
