// SPDX-License-Identifier: Apache-2.0

package queryapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Server is a store that a provider reaches over HTTP.
type Server struct {
	// Act is the activation of the provider. A call holds a lease of it and ends when it
	// begins to unload.
	Act *kernel.Context
	// Client is the client of the dialer. Ask follows no redirect, whatever Client does.
	Client *http.Client
	// Base is the base of the API, as BaseURL returns it.
	Base string
	// MaxBytes is the size of the largest answer, after its content encoding is undone.
	MaxBytes int64
	// Token returns the credential of a call, for the tenant of its context: a bearer token, or
	// with Basic user:password. Nil is a store that takes no credential: it cannot tell tenants
	// apart, so it is asked for the tenant of a site with one and for no other (ADR-028 decision 5).
	Token func(ctx context.Context) ([]byte, error)
	Basic bool
}

// siteTenant is the tenant of a site with one. Tenant create refuses its id, so a profile with
// many has none of that name (00-decisions.md §5.1).
const siteTenant = "default"

// BaseURL returns the base of the API below prefix at endpoint, an http or https URL with no
// user, query or fragment. The error repeats nothing of endpoint.
func BaseURL(endpoint, prefix string) (string, error) {
	u, err := url.Parse(endpoint)
	switch {
	case err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "":
		return "", errors.New("endpoint must be an http or https URL with a host")
	case u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return "", errors.New("endpoint must hold no user, query or fragment: the credential is the secret that auth.secret names")
	}
	return strings.TrimRight(u.String(), "/") + prefix, nil
}

// Refusal is the error of an answer of Ask whose status is no 200, for a reader whose API has no
// envelope of the two dialects.
func (*Server) Refusal(status int, body []byte) error { return refusal(status, string(body)) }

// Ask is the Ask of the server. A body that is no answer to a query holds no token.
func (s *Server) Ask(ctx context.Context, c Call) (status int, body []byte, err error) {
	leave, ok := s.Act.Enter()
	if !ok {
		return 0, nil, fmt.Errorf("query after release: %w", kernel.ErrInactive)
	}
	defer leave()
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(s.Act.Std(), cancel)()
	status, body, err = s.get(callCtx, c)
	switch {
	case err == nil:
		return status, body, nil
	case ctx.Err() != nil:
		return 0, nil, ctx.Err()
	case s.Act.Std().Err() != nil:
		return 0, nil, fmt.Errorf("query while the provider unloads: %w", kernel.ErrInactive)
	}
	return 0, nil, err
}

func (s *Server) get(ctx context.Context, c Call) (int, []byte, error) {
	if h, _ := tenants.FromContext(ctx); s.Token == nil && h.Tenant() != siteTenant {
		return 0, nil, fmt.Errorf("%w: with no auth.secret the row serves the tenant %s alone", ErrDenied, siteTenant)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.Base+c.Path+"?"+c.Params.Encode(), nil)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: the path of the call", ErrRequest)
	}
	req.Header.Set("Accept", "application/json")
	var hidden []string
	if s.Token != nil {
		token, err := s.Token(ctx)
		if err != nil {
			kind := ErrUnavailable
			if errors.Is(err, secrets.ErrNotFound) {
				kind = ErrDenied
			}
			return 0, nil, fmt.Errorf("%w: the secret that auth.secret names: %w", kind, err)
		}
		if hidden, err = s.authorize(req, token); err != nil {
			return 0, nil, err
		}
	}
	hc := *s.Client
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := hc.Do(req)
	if err != nil {
		var ue *url.Error // its text holds the whole query
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return 0, nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, s.MaxBytes+1))
	switch {
	case int64(len(body)) > s.MaxBytes && res.StatusCode == http.StatusOK:
		return 0, nil, fmt.Errorf("%w: maxBytes is %d", ErrTooLarge, s.MaxBytes)
	case err != nil:
		return 0, nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if res.StatusCode != http.StatusOK {
		body = []byte(secrets.Hide(string(body), hidden...))
	}
	return res.StatusCode, body, nil
}

// authorize puts the credential into req and returns what no error may repeat.
// The end of a line that a file or an editor leaves is no part of a credential.
func (s *Server) authorize(req *http.Request, secret []byte) (hidden []string, err error) {
	if !s.Basic {
		token := string(bytes.TrimSpace(secret))
		if token == "" || strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r > '~' }) {
			return nil, fmt.Errorf("%w: the secret that auth.secret names is no bearer token", ErrDenied)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		return []string{token}, nil
	}
	pair := string(bytes.TrimRight(secret, "\r\n"))
	user, password, ok := strings.Cut(pair, ":")
	if !ok || !utf8.ValidString(pair) || strings.ContainsFunc(pair, unicode.IsControl) {
		return nil, fmt.Errorf("%w: the secret that auth.secret names is no user:password", ErrDenied)
	}
	req.SetBasicAuth(user, password)
	_, sent, _ := strings.Cut(req.Header.Get("Authorization"), " ")
	return []string{sent, pair, password}, nil
}
