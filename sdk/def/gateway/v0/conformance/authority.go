// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"testing"
	"time"
)

// Authority signs certificates, as that of a site does.
type Authority struct{ tls.Certificate }

// NewAuthority makes one, for a day: an exit runs behind it for an hour.
func NewAuthority(t testing.TB) *Authority {
	return &Authority{issue(t, nil, "", 24*time.Hour)}
}

// PEM is the certificate of the authority.
func (a *Authority) PEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: a.Certificate.Certificate[0]})
}

// Issue returns a certificate for host, a name or an address, that ends after life.
func (a *Authority) Issue(t testing.TB, host string, life time.Duration) tls.Certificate {
	return issue(t, a, host, life)
}

func issue(t testing.TB, by *Authority, host string, life time.Duration) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "of " + host}, NotBefore: time.Now().Add(-24 * time.Hour), NotAfter: time.Now().Add(life), BasicConstraintsValid: true}
	parent, signer := c, any(key)
	if c.IsCA = by == nil; !c.IsCA {
		parent, signer = by.Leaf, by.PrivateKey
	}
	if ip := net.ParseIP(host); ip != nil {
		c.IPAddresses = []net.IP{ip}
	} else if host != "" {
		c.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, c, parent, key.Public(), signer)
	if err == nil {
		c, err = x509.ParseCertificate(der)
	}
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: c}
}
