// SPDX-License-Identifier: Apache-2.0

package notifieremail_test

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const relayName = "mail.example.com"

var certificate tls.Certificate

// The row trusts the authorities of the system, so the certificate of the stand-in is made one of
// them for this process.
func TestMain(m *testing.M) {
	os.Exit(func() int {
		dir, err := os.MkdirTemp("", "notifier-email")
		if err != nil {
			panic(err)
		}
		defer os.RemoveAll(dir)
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			panic(err)
		}
		own := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{relayName}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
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

// mailed is one mail that the relay took.
type mailed struct {
	from   string
	to     []string
	secure bool   // it came over TLS
	auth   string // the AUTH line of its connection
	raw    string
}

// relay is an SMTP server of the test: RFC 5321 as far as a client that sends one mail goes.
type relay struct {
	addr string

	mu      sync.Mutex
	taken   []mailed
	verbs   []string          // of every command, in order
	replies map[string]string // by verb, or by an address in RCPT: a reply in place of the usual one
	plain   bool              // it does not offer STARTTLS
	stalls  string            // the verb that it leaves unanswered
	pause   time.Duration     // before each answer
}

func serve(t *testing.T, implicit bool) *relay {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &relay{addr: l.Addr().String(), replies: map[string]string{}}
	var open sync.WaitGroup
	open.Go(func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			open.Go(func() {
				stop := time.AfterFunc(20*time.Second, func() { conn.Close() })
				defer stop.Stop()
				defer conn.Close()
				if implicit {
					conn = tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{certificate}})
				}
				r.talk(conn, implicit)
			})
		}
	})
	t.Cleanup(func() { l.Close(); open.Wait() })
	return r
}

func (r *relay) set(change func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	change()
}

func (r *relay) mails() []mailed {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.taken)
}

func (r *relay) heard(verb string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Contains(r.verbs, verb)
}

func (r *relay) talk(conn net.Conn, secure bool) {
	in := bufio.NewReader(conn)
	say := func(s string) { fmt.Fprint(conn, s+"\r\n") }
	say("220 " + relayName + " ESMTP")
	m := mailed{secure: secure}
	for {
		line, err := in.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		verb, _, _ := strings.Cut(strings.ToUpper(line), " ")
		r.mu.Lock()
		r.verbs = append(r.verbs, verb)
		reply, plain, stalls, pause := r.replies[verb], r.plain, r.stalls == verb, r.pause
		if at := strings.IndexByte(line, '<'); verb == "RCPT" && at >= 0 {
			reply = r.replies[strings.Trim(line[at:], "<>")]
		}
		r.mu.Unlock()
		time.Sleep(pause)
		if stalls {
			_, _ = io.Copy(io.Discard, in)
			return
		}
		if reply != "" {
			say(reply)
			continue
		}
		switch verb {
		case "EHLO":
			say("250-" + relayName)
			if !plain && !m.secure {
				say("250-STARTTLS")
			}
			say("250 AUTH PLAIN")
		case "STARTTLS":
			say("220 go on")
			conn = tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{certificate}})
			in, m = bufio.NewReader(conn), mailed{secure: true}
		case "AUTH":
			m.auth = line
			say("235 welcome")
		case "MAIL":
			m.from = line
			say("250 ok")
		case "RCPT":
			m.to = append(m.to, strings.Trim(line[strings.IndexByte(line, '<'):], "<>"))
			say("250 ok")
		case "DATA":
			say("354 go on")
			var b strings.Builder
			for {
				line, err := in.ReadString('\n')
				if err != nil {
					return
				}
				if line == ".\r\n" {
					break
				}
				b.WriteString(strings.TrimPrefix(line, "."))
			}
			r.mu.Lock()
			end := r.replies["."]
			if end == "" {
				m.raw = b.String()
				r.taken = append(r.taken, m)
				end = "250 taken"
			}
			r.mu.Unlock()
			say(end)
		case "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}
