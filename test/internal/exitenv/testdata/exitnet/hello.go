// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"syscall"
	"time"
)

// hello distinguishes refusal by a listener from failure to reach it at all.
// It sends only the HTTP/2 preface and an empty SETTINGS, no RPC or site data.
func hello(addr string, key bool) error {
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	fmt.Println("connected")
	if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	if key {
		cert, err := throwaway()
		if err != nil {
			return err
		}
		// No trusted pair is available in this test. Present the unrelated
		// certificate even when its issuer is not on the server's list.
		client := tls.Client(c, &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true, NextProtos: []string{"h2"},
			GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return cert, nil }})
		if err := client.Handshake(); err != nil {
			return refusal(err)
		}
		c = client
	}
	if _, err := io.WriteString(c, "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n\x00\x00\x00\x04\x00\x00\x00\x00\x00"); err != nil {
		return refusal(err)
	}
	// Even one byte of application data rules out a clean refusal. A TLS
	// alert on the encrypted path is an error from Read, not a frame.
	var first [1]byte
	if _, err := io.ReadFull(c, first[:]); err != nil {
		return refusal(err)
	}
	fmt.Println("answered")
	return nil
}

// A timeout or a local error is not proof that the peer refused the call.
func refusal(err error) error {
	if e, ok := errors.AsType[*net.OpError](err); ok && e.Op == "remote error" ||
		errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) {
		fmt.Println("refused")
		return nil
	}
	return err
}

// throwaway makes an unrelated client certificate in memory for this dial only.
func throwaway() (*tls.Certificate, error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	t := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, t, t, &k.PublicKey, k)
	if err != nil {
		return nil, err
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: k}, nil
}
