// SPDX-License-Identifier: Apache-2.0

package submit

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

const (
	dialWait  = 5 * time.Second // of one connection, its handshake included
	maxAnswer = 16 << 20        // of one request, in bytes
)

// Ask is a request of aiopsctl to the plugin manager of the process that runs Profile on Home.
type Ask struct {
	Home, Profile     string
	Key               []byte // site.key, the private key of the site operator
	Route             string // under pluginmanager.Root, such as enable
	Body              wire.Request
	ConnectWait, Wait time.Duration // as those of Request
}

// Reply is what the process made of an Ask.
type Reply struct {
	// Kind is Final where the process answered: with Last, the last line of the answer, or with
	// Result alone, that of an operation whose last line was lost. RestartRequired: it took no request
	// within the connect window, and NotRunning: it ended before it did, so nothing was done in
	// both. NoFinal and Unknown are those of an Outcome.
	Kind   Kind
	Last   *pluginmanager.Answer
	Result *wire.Result
	// Seen is the last line of an operation that ended in the process before its verdict, as the one
	// that restarts the plugin manager does.
	Seen   *pluginmanager.Answer
	IDs    []reload.ID
	Status reload.Status
	Why    string // what Unknown and RestartRequired know of the reason
	Lost   bool   // a request may have reached the process
}

// state is what one try of a request came to.
type state int

const (
	away     state = iota // no connection stood, or nobody serves the route yet
	lost                  // a connection stood, and ended before the last line
	answered              // the last line came
)

type session struct {
	Ask
	r      Reply
	until  time.Time // the end of Wait
	sent   bool      // a request reached a handler, or may have
	second bool      // the second submission was made
}

func (a Ask) session() *session {
	b := Request{ConnectWait: a.ConnectWait, Wait: a.Wait}.bounded()
	a.ConnectWait, a.Wait = b.ConnectWait, b.Wait
	return &session{Ask: a, until: time.Now().Add(a.Wait)}
}

// Do asks for an operation and waits for its end (ADR-062 decisions 9 and 10). An end of the
// connection after an id asks for that operation on a new connection; an end before the first line,
// an id that the process does not know, and a result abandoned without state-unknown ask once more, at
// most once. The manager restores the files or keeps them. Do returns an error only when ctx ends, with
// what was heard until then.
func Do(ctx context.Context, a Ask) (Reply, error) {
	s := a.session()
	id := reload.ID(0) // the operation awaited, 0 for one that is still to be asked for
	for {
		method, route, body := http.MethodPost, a.Route, &a.Body
		if id != 0 {
			method, route, body = http.MethodGet, "operations/"+strconv.FormatUint(uint64(id), 10), nil
		}
		last, st, err := s.reach(ctx, method, route, body)
		again := false // ask for the operation once more
		switch {
		case err != nil:
			return s.end(Unknown), err
		case st == away && s.sent:
			return s.end(Unknown), nil
		case st == away && !Running(a.Home, a.Profile):
			return s.end(NotRunning), nil
		case st == away:
			return s.end(RestartRequired), nil
		case st == lost && !time.Now().Before(s.until):
			return s.end(Unknown), nil
		case st == lost && len(s.r.IDs) > 0 && !s.r.Status.Done(): // of this submission, or of the first
			if id = s.r.IDs[len(s.r.IDs)-1]; s.pause(ctx) != nil {
				return s.end(Unknown), ctx.Err()
			}
		case st == lost:
			again = true
		case id == 0:
			if unheard(last) {
				s.r.Seen, id = last, last.Change.IDs[len(last.Change.IDs)-1]
				continue
			}
			if s.second && last.Result == nil && last.Error != nil {
				// What the first one asked for may be what the second is refused for.
				s.r.Why = "the first answer was lost, and the second one is: " + last.Error.Text
				return s.end(Unknown), nil
			}
			s.r.Last = last
			return s.end(Final), nil
		case last.Error.Has(wire.CauseBusy):
			if s.pause(ctx) != nil {
				return s.end(Unknown), ctx.Err()
			}
		case last.Error.Has(wire.CauseUnknown): // the process was replaced, or its history evicted the id
			again = true
		case last.Result == nil:
			s.r.Why = "the process does not say how it ended"
			if last.Error != nil {
				s.r.Why = last.Error.Text
			}
			return s.end(Unknown), nil
		case last.Result.Status == reload.Abandoned && !last.Result.Error.Has(wire.CauseStateUnknown):
			again = true // its generation never touched the tree (ADR-059 decision 48)
		default:
			s.r.Result = last.Result
			return s.end(Final), nil
		}
		if again {
			if s.second {
				return s.end(NoFinal), nil
			}
			s.second, id, s.r.Seen = true, 0, nil
		}
	}
}

// Once asks once and never again once a connection stood, as for a purge. A Reply of Unknown has no
// answer: nobody knows what was done.
func Once(ctx context.Context, a Ask) (Reply, error) {
	s := a.session()
	last, st, err := s.reach(ctx, http.MethodPost, a.Route, &a.Body)
	switch {
	case err != nil:
		return s.end(Unknown), err
	case st == away:
		return s.end(RestartRequired), nil
	case st == lost:
		return s.end(Unknown), nil
	}
	s.r.Last = last
	return s.end(Final), nil
}

// Drained asks what the providers of the durable-class keys say (ADR-062 decision 28), with no wait for
// a connection. why says why there is no answer, "" where there is one; the error is that of ctx.
func Drained(ctx context.Context, a Ask) (as []wire.Drained, why string, err error) {
	s := a.session()
	last, st, err := s.try(ctx, http.MethodGet, "drained", nil)
	switch {
	case err != nil:
		return nil, "", err
	case st != answered:
		return nil, "the running process did not answer: " + s.r.Why, nil
	case last.Error != nil:
		return nil, "the running process refused the request: " + last.Error.Text, nil
	case last.Drained == nil:
		return nil, "the running process answered in another form", nil
	}
	return last.Drained, "", nil
}

func (s *session) end(k Kind) Reply {
	s.r.Kind, s.r.Lost = k, s.sent
	return s.r
}

func (s *session) pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(retryEvery):
		return nil
	}
}

// reach makes the request, and again every 100 ms while no connection stands or nobody serves the
// route, until the connect window is over, the process ends, or Wait elapsed.
func (s *session) reach(ctx context.Context, method, route string, body *wire.Request) (*pluginmanager.Answer, state, error) {
	from := time.Now()
	for {
		last, st, err := s.try(ctx, method, route, body)
		if err != nil || st != away {
			return last, st, err
		}
		if !time.Now().Before(from.Add(s.ConnectWait)) || !time.Now().Before(s.until) || !Running(s.Home, s.Profile) {
			return nil, away, nil
		}
		if err := s.pause(ctx); err != nil {
			return nil, st, err
		}
	}
}

// try makes one request on a connection of its own, and hears its lines. The error is that of ctx.
func (s *session) try(ctx context.Context, method, route string, body *wire.Request) (*pluginmanager.Answer, state, error) {
	bound, cancel := context.WithDeadline(ctx, s.until)
	defer cancel()
	gone := func(err error, st state) (*pluginmanager.Answer, state, error) {
		s.r.Why = err.Error()
		return nil, st, ctx.Err()
	}
	at, der, err := admin(s.Home)
	if err != nil {
		return gone(err, away)
	}
	token, err := wire.SiteToken(s.Key, wire.SiteAudience(der), time.Now())
	if err != nil {
		return gone(err, away)
	}
	var b []byte
	if body != nil {
		if b, err = json.Marshal(body); err != nil {
			return gone(err, away)
		}
	}
	req, err := http.NewRequestWithContext(bound, method, "https://"+at+strings.TrimSuffix(pluginmanager.Root+"/"+route, "/"), bytes.NewReader(b))
	if err != nil {
		return gone(err, away)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	stood := false
	tr := &http.Transport{DisableKeepAlives: true, DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, dialWait)
		defer cancel()
		raw, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		conn := tls.Client(raw, only(der))
		if err := conn.HandshakeContext(ctx); err != nil {
			_ = raw.Close()
			return nil, err
		}
		stood = true
		return conn, nil
	}}
	defer tr.CloseIdleConnections()
	res, err := tr.RoundTrip(req) // which follows no redirect
	if err != nil && !stood {
		return gone(err, away)
	}
	if err != nil {
		s.sent = true
		return gone(err, lost)
	}
	defer res.Body.Close()
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") { // http-server refuses it, and no handler ran
		says, _ := io.ReadAll(io.LimitReader(res.Body, 1<<10))
		text := fmt.Sprintf("%s: %s", res.Status, strings.TrimSpace(string(says)))
		switch res.StatusCode {
		case http.StatusServiceUnavailable, http.StatusNotFound: // the row of the route is not there, or not yet
			return gone(errors.New(text), away)
		case http.StatusForbidden:
			return &pluginmanager.Answer{Error: wire.NewError(text, wire.CausePeer)}, answered, ctx.Err()
		case http.StatusUnauthorized:
			if s.sent { // the process took the key before: the row that knows it restarts
				return gone(errors.New(text), away)
			}
			return &pluginmanager.Answer{Error: wire.NewError(text+": the site has no enabled row of aiops/identity-site-operator, or does not know the key in operator/ of the home", wire.CausePeer)}, answered, ctx.Err()
		}
		s.sent = true
		return gone(errors.New("an answer of another form: "+text), lost)
	}
	for d := json.NewDecoder(io.LimitReader(res.Body, maxAnswer)); ; {
		var a pluginmanager.Answer
		if err := d.Decode(&a); err != nil {
			s.sent = true
			return gone(err, lost)
		}
		if a.Change == nil && a.Error.Has(wire.CauseClosed) { // no manager serves the process yet
			return gone(errors.New(a.Error.Text), away)
		}
		s.sent = true
		s.hear(a)
		if a.Change != nil || a.Error != nil || a.Result == nil || a.Result.Status.Done() {
			return &a, answered, nil
		}
	}
}

// hear keeps the ids and the last status that a line has.
func (s *session) hear(a pluginmanager.Answer) {
	ids := []reload.ID(nil)
	if a.Change != nil {
		ids = a.Change.IDs
		if a.Change.Last != "" {
			s.r.Status = a.Change.Last
		}
	}
	if a.Result != nil {
		ids, s.r.Status = append(slices.Clone(ids), a.Result.ID), a.Result.Status
	}
	for _, id := range ids {
		if !slices.Contains(s.r.IDs, id) {
			s.r.IDs = append(s.r.IDs, id)
		}
	}
}

// unheard reports whether a is the last line of an operation that the queue took and whose end the
// manager did not hear.
func unheard(a *pluginmanager.Answer) bool {
	return a.Change != nil && len(a.Change.IDs) > 0 && a.Result == nil && a.Error.Has(wire.CauseSubmission) && strings.Contains(a.Error.Text, string(Unknown))
}

// admin reads where the internal listener of the process on home is, and its certificate.
func admin(home string) (address string, der []byte, err error) {
	file := filepath.Join(home, reload.RunDir, httpdef.AdminFile)
	b, err := os.ReadFile(file)
	var at httpdef.Admin
	if err == nil {
		err = json.Unmarshal(b, &at)
	}
	if err != nil {
		return "", nil, err
	}
	block, _ := pem.Decode([]byte(at.Certificate))
	if block == nil || at.Port <= 0 {
		return "", nil, fmt.Errorf("%s names no port or no certificate", file)
	}
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(at.Port)), block.Bytes, nil
}

// only is the TLS of a client that takes the certificate der and no other: whoever else listens on
// the port has not its key.
func only(der []byte) *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true, // the comparison below is the whole check
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 || !bytes.Equal(raw[0], der) {
				return errors.New("another process listens on the port of the internal listener")
			}
			return nil
		}}
}
