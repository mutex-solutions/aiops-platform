// SPDX-License-Identifier: Apache-2.0

// Command people is the OpenID Connect issuer of a site that one person tries (ADR-070 decision 3), which the site
// takes by identity-oidc as any other. Whoever reads its directory is everybody on that site.
//
//	people make <directory>              a key and a certificate that it signs itself, or those that are there
//	people serve <directory>             the issuer
//	people token <directory> <subject>   a token of that person for twelve hours
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

const (
	issuer   = "https://people:9443"
	audience = "aiops"
	listen   = ":9443"
	kid      = "1" // of the one key
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "people:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	switch {
	case len(args) == 2 && args[0] == "make":
		return create(filepath.Join(args[1], "cert.pem"), filepath.Join(args[1], "key.pem"))
	case len(args) == 2 && args[0] == "serve", len(args) == 3 && args[0] == "token" && args[2] != "":
	default:
		return errors.New("usage: people make <directory> | people serve <directory> | people token <directory> <subject>")
	}
	pair, err := tls.LoadX509KeyPair(filepath.Join(args[1], "cert.pem"), filepath.Join(args[1], "key.pem"))
	if err != nil {
		return err
	}
	if args[0] == "serve" {
		srv := &http.Server{Addr: listen, Handler: handler(pair), ReadHeaderTimeout: 10 * time.Second, TLSConfig: &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}}
		return srv.ListenAndServeTLS("", "")
	}
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: jose.JSONWebKey{Key: pair.PrivateKey, KeyID: kid}}, nil)
	if err != nil {
		return err
	}
	now := time.Now()
	text, err := jwt.Signed(s).Claims(map[string]any{"iss": issuer, "sub": args[2], "aud": audience, "iat": now.Unix(), "exp": now.Add(12 * time.Hour).Unix()}).Serialize()
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, text)
	return err
}

// create keeps a pair that is there, since the site trusts its certificate.
func create(cert, key string) error {
	if _, err := tls.LoadX509KeyPair(cert, key); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	now := time.Now()
	of := &x509.Certificate{SerialNumber: big.NewInt(now.UnixNano()), DNSNames: []string{"people"}, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(0, 0, 30),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	c, err := x509.CreateCertificate(rand.Reader, of, of, &k.PublicKey, k)
	if err != nil {
		return err
	}
	raw, err := x509.MarshalPKCS8PrivateKey(k)
	return errors.Join(err,
		os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw}), 0o600),
		os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c}), 0o600))
}

// handler answers the two requests by which a site finds the key, and no other one.
func handler(pair tls.Certificate) http.Handler {
	key := jose.JSONWebKey{Key: pair.PrivateKey, KeyID: kid, Algorithm: string(jose.ES256), Use: "sig"}
	said := map[string]any{
		"GET /.well-known/openid-configuration": map[string]any{"issuer": issuer, "jwks_uri": issuer + "/keys", "id_token_signing_alg_values_supported": []string{"ES256"}},
		"GET /keys":                             jose.JSONWebKeySet{Keys: []jose.JSONWebKey{key.Public()}},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if v, ok := said[r.Method+" "+r.URL.Path]; ok {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
			return
		}
		http.NotFound(w, r)
	})
}
