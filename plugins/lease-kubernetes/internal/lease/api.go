// SPDX-License-Identifier: Apache-2.0

package lease

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
)

// namespace is where the accounts of the catalogue and the Secrets of the leases are (ADR-019 decision 2).
const namespace = "aiops-leases"

// longest is the size of the largest answer that is read.
const longest = 8 << 20

// api is an API server with a credential for it.
type api struct {
	at, token string
	roots     *x509.CertPool
	http      *http.Client
}

func (r *row) open(at, token string, roots *x509.CertPool) *api {
	a := &api{at: at, token: token, roots: roots, http: dialer.Client(r.dialer, 0)}
	if roots != nil {
		dialer.Trust(a.http, roots)
	}
	return a
}

func (a *api) close() { a.http.CloseIdleConnections() }

// send makes one request, follows no redirect and reads the answer whole. Nothing that comes back holds
// the credential: not the answer, whatever the server put into it, and no error.
func (a *api) send(ctx context.Context, method, path, media string, body []byte) (*http.Response, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, a.at+path, bytes.NewReader(body))
	if err != nil {
		return nil, nil, errors.New("lease-kubernetes: the address of the cluster gives no request")
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "aiops")
	if len(body) > 0 {
		req.Header.Set("Content-Type", media)
	}
	res, err := a.http.Transport.RoundTrip(req)
	if err != nil {
		return nil, nil, a.scrub(ctx, err)
	}
	defer res.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(res.Body, longest+1))
	switch {
	case err != nil:
		return nil, nil, a.scrub(ctx, err)
	case len(answer) > longest:
		return nil, nil, errors.New("lease-kubernetes: the answer of the cluster is longer than 8 MiB")
	}
	return res, bytes.ReplaceAll(answer, []byte(a.token), []byte("[credential]")), nil
}

func (a *api) scrub(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("lease-kubernetes: the cluster does not answer: %s", strings.ReplaceAll(err.Error(), a.token, "[credential]"))
}

// asks makes a request of the issuer and reads its answer into out. An answer with one of the codes in
// fine is no error.
func (a *api) asks(ctx context.Context, method, path string, in, out any, fine ...int) (code int, err error) {
	body, err := json.Marshal(in)
	if err != nil {
		return 0, err
	}
	res, answer, err := a.send(ctx, method, path, "application/json", body)
	if err != nil {
		return 0, err
	}
	switch code = res.StatusCode; {
	case slices.Contains(fine, code):
	case code < 200 || code > 299:
		var status struct{ Message string }
		_ = json.Unmarshal(answer, &status)
		return code, fmt.Errorf("lease-kubernetes: the cluster answers %s %s with %d: %s", method, path, code, status.Message)
	case out != nil && json.Unmarshal(answer, out) != nil:
		return code, fmt.Errorf("lease-kubernetes: the cluster answers %s %s with no object", method, path)
	}
	return code, nil
}

type object = map[string]any

const secretsPath = "/api/v1/namespaces/" + namespace + "/secrets"

// holds creates the Secret of a lease, which is empty, and returns its UID. One of that name is of an
// earlier call for the change that ended without its End: it goes, and its token with it. The issuer
// cannot read a Secret, so it cannot take one over.
func (a *api) holds(ctx context.Context, name string) (uid string, err error) {
	var made struct{ Metadata struct{ UID string } }
	in := object{"apiVersion": "v1", "kind": "Secret", "type": "Opaque", "metadata": object{"name": name, "labels": object{"app.kubernetes.io/managed-by": "aiops", "app.kubernetes.io/component": "lease"}}}
	for range 2 {
		code, err := a.asks(ctx, http.MethodPost, secretsPath, in, &made, http.StatusConflict)
		if err != nil {
			return "", err
		}
		if code != http.StatusConflict {
			break
		}
		if err := a.drops(ctx, name); err != nil {
			return "", err
		}
	}
	if made.Metadata.UID == "" {
		return "", errors.New("lease-kubernetes: the cluster keeps no Secret for the lease")
	}
	return made.Metadata.UID, nil
}

// drops deletes the Secret of a lease, which ends its token. One that is not there is no error.
func (a *api) drops(ctx context.Context, name string) error {
	_, err := a.asks(ctx, http.MethodDelete, secretsPath+"/"+url.PathEscape(name), object{}, nil, http.StatusNotFound)
	return err
}

// mints asks for a token of account that is bound to the Secret, and says how long it lasts.
func (a *api) mints(ctx context.Context, account, secret, uid string) (token string, lasts time.Duration, err error) {
	var got struct {
		Spec   struct{ ExpirationSeconds int64 }
		Status struct{ Token string }
	}
	in := object{"apiVersion": "authentication.k8s.io/v1", "kind": "TokenRequest", "spec": object{"expirationSeconds": int64(life / time.Second),
		"boundObjectRef": object{"apiVersion": "v1", "kind": "Secret", "name": secret, "uid": uid}}}
	if _, err = a.asks(ctx, http.MethodPost, "/api/v1/namespaces/"+namespace+"/serviceaccounts/"+account+"/token", in, &got); err != nil {
		return "", 0, err
	}
	if got.Status.Token == "" || got.Spec.ExpirationSeconds <= 0 {
		return "", 0, errors.New("lease-kubernetes: the cluster gives no token")
	}
	return got.Status.Token, time.Duration(got.Spec.ExpirationSeconds) * time.Second, nil
}

// errOutside refuses a request of an executor that is not the write of its lease or the get of the same
// object. Nothing was sent.
var errOutside = errors.New("lease-kubernetes: the lease is not for this request")

var errOver = errors.New("lease-kubernetes: the lease has ended")

// client is the one thing of a lease that an executor gets. It is a func, so nothing that prints it or
// walks it finds the token.
type client func(*http.Request) (*http.Response, error)

func (c client) RoundTrip(req *http.Request) (*http.Response, error) { return c(req) }

// held is what a process knows of a lease that it gave: its way to the cluster, and the requests under way.
type held struct {
	api *api

	mu    sync.Mutex
	over  bool
	calls map[*context.CancelFunc]bool
}

// begins takes a request in, unless the lease is over.
func (h *held) begins(cancel *context.CancelFunc) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.over {
		h.calls[cancel] = true
	}
	return !h.over
}

func (h *held) done(cancel *context.CancelFunc) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.calls, cancel)
}

func (h *held) end() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.over = true
	for cancel := range h.calls {
		(*cancel)()
	}
	h.api.close()
}

// keeps has h in the place of the lease with the Secret of, which ends the one that was there.
func (r *row) keeps(of string, h *held) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if before := r.live[of]; before != nil {
		before.end()
	}
	if delete(r.live, of); h != nil {
		r.live[of] = h
	}
}

// plain is the time of a request with the values of the call that made the lease: what the executor put
// into its context, such as a trace, would see the header with the token.
type plain struct {
	context.Context
	values context.Context
}

func (p plain) Value(key any) any { return p.values.Value(key) }

// client returns the client of the lease with the Secret of, which sends to a what f admits until expires,
// until its End or until the row leaves. ctx is that of the Write, whose tenant dials.
func (r *row) client(ctx context.Context, a *api, f form, of string, expires time.Time) client {
	h := &held{api: a, calls: map[*context.CancelFunc]bool{}}
	r.keeps(of, h)
	values := context.WithoutCancel(ctx)
	return func(req *http.Request) (*http.Response, error) {
		var body []byte
		if req.Body != nil {
			var err error
			body, err = io.ReadAll(io.LimitReader(req.Body, longest))
			_ = req.Body.Close()
			if err != nil {
				return nil, err
			}
		}
		sent, err := f.admits(req, body)
		if err != nil {
			return nil, err
		}
		leave, ok := r.act.Enter()
		if !ok {
			return nil, errOver
		}
		defer leave()
		within, cancel := context.WithCancel(plain{req.Context(), values})
		defer cancel()
		if !r.clock.Now().Before(expires) || r.act.Std().Err() != nil || !h.begins(&cancel) {
			return nil, errOver
		}
		defer h.done(&cancel)
		res, answer, err := a.send(within, req.Method, f.path, f.media, sent)
		switch {
		case err != nil && req.Context().Err() != nil:
			return nil, req.Context().Err()
		case err != nil && within.Err() != nil:
			return nil, errOver
		case err != nil:
			return nil, err
		}
		// Of the answer the executor gets the code and the text. The request that led to it holds the
		// token, so the answer names the one that the executor made.
		return &http.Response{Status: res.Status, StatusCode: res.StatusCode, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Request: req,
			Header:        http.Header{"Content-Type": {res.Header.Get("Content-Type")}},
			ContentLength: int64(len(answer)), Body: io.NopCloser(bytes.NewReader(answer))}, nil
	}
}
