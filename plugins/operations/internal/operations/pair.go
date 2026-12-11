// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io/fs"
	"math/big"
	"net/url"
	"os"
	"regexp"
	"time"
)

// okID reports whether id is a plugin id: <owner>/<name>, each segment kebab-case
// (ADR-048 decisions 4 and 29).
func okID(id string) bool {
	return regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*/[a-z][a-z0-9]*(-[a-z0-9]+)*$`).MatchString(id)
}

// Pair makes the key pairs of the remote plugin id in the home dir, in one write under
// its lock, and writes nothing outside that home (ADR-041 decision 27). Its write waits
// for the lock as a second writer does, up to two minutes, the default of the row
// (ADR-061 decision 19).
func Pair(ctx context.Context, dir, id string) error {
	h, err := Library{LockWait: 2 * time.Minute}.home(dir)
	if err == nil {
		_, err = h.Write(ctx, Write{Command: "pair " + id, Plan: func() ([]Change, error) { return h.pairs(id) }})
	}
	return err
}

// pairs is the one function that makes a pair, whoever calls it (ADR-041 decisions 20,
// 23 and 27; ADR-047 decisions 28 and 43). It returns the changes, in rename order, of
// the pairs of the remote plugin id: the kernel's pair in remote/kernel/ where neither
// of its files is there, a new pair of the instance with kernel.pem, a copy of the
// kernel's certificate, in remote/instances/<id>/, and the pin, the instance's
// certificate, at remote/pins/<id>/cert.pem. It reads the home under the lock of the
// write whose plan calls it. The kernel's pair is kept, or refused where one of its
// files is missing, and never made again here; the instance's pair is new at each call,
// so the caller decides when one is due (ADR-041 decision 26).
func (h Home) pairs(id string) ([]Change, error) {
	if !okID(id) {
		return nil, usage("%q is not a plugin id <owner>/<name>, each kebab-case", id)
	}
	var changes []Change
	kernel, err := os.ReadFile(h.path("remote/kernel/cert.pem"))
	_, kerr := os.Stat(h.path("remote/kernel/key.pem"))
	switch {
	case errors.Is(err, fs.ErrNotExist) && errors.Is(kerr, fs.ErrNotExist):
		var key []byte
		if key, kernel, err = newKernelPair(); err != nil {
			return nil, err
		}
		changes = append(changes, Change{Path: "remote/kernel", Files: map[string][]byte{"key.pem": key, "cert.pem": kernel}})
	case err != nil || kerr != nil:
		return nil, refused("the kernel's pair in %s is not whole: %v (ADR-041 decision 23)", h.path("remote/kernel"), errors.Join(err, kerr))
	}
	key, cert, err := newPair(id, &url.URL{Scheme: "aiops", Host: "plugin", Path: "/" + id}, x509.ExtKeyUsageServerAuth)
	if err != nil {
		return nil, err
	}
	return append(changes,
		Change{Path: "remote/instances/" + id, Files: map[string][]byte{"key.pem": key, "cert.pem": cert, "kernel.pem": kernel}, Instance: true},
		Change{Path: "remote/pins/" + id + "/cert.pem", Data: cert}), nil
}

// newKernelPair makes a pair of the kernel, with newPair.
func newKernelPair() (key, cert []byte, err error) {
	return newPair("aiops-kernel", &url.URL{Scheme: "aiops", Host: "kernel"}, x509.ExtKeyUsageClientAuth)
}

// newPair makes a key pair and its certificate in the form of ADR-041 decision 20, with
// the standard library alone: ECDSA on P-256, and a self-signed X.509 certificate of
// version 3 with the common name cn and the one URI name uri, not a certificate
// authority (critical), for digital signature with the extended usage use, valid from
// an hour before it is made to 9999-12-31T23:59:59Z, with a serial of 128 random bits.
// Both are PEM, the key in PKCS #8.
func newPair(cn string, uri *url.URL, use x509.ExtKeyUsage) (key, cert []byte, err error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, nil, err
	}
	c := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: cn}, URIs: []*url.URL{uri},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{use}, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, c, c, &k.PublicKey, k)
	if err != nil {
		return nil, nil, err
	}
	p8, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: p8}), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), nil
}
