// SPDX-License-Identifier: Apache-2.0

// Package site is the call of the routes of an operator of signals that each command of
// command-signals makes (ADR-047 decision 88): where the site is, who asks, and what an answer says.
package site

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// The environment of a call, as command-fleet has it. The token is that of an identity provider of
// the site, and is in no flag, since the arguments of a process are for every user of the host to
// read.
const (
	URLVariable   = "AIOPS_API_URL"
	TokenVariable = "AIOPS_API_TOKEN"
)

const (
	callWait  = time.Minute
	maxAnswer = 4 << 20
	root      = "/v1/admin/signals/"
)

// Client calls one site. URL and TokenFile stand for what the environment does not say, and CAFile
// holds the authorities of its certificate, "" for those of the system. With no address at all the site
// is the process on the home of the command, which says in run/admin.json where its internal listener is
// and which certificate it has, and no other one is taken (ADR-067 decision 10).
type Client struct {
	Dial                   dialer.Dialer
	URL, TokenFile, CAFile string
}

// Address reads the base address of the internal listener of a site. A token goes over TLS, or stays
// on this host.
func Address(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "":
		return nil, fmt.Errorf("command-signals: %q is no address of a site, such as https://aiops.example.com:8081", raw)
	case u.Scheme == "https":
		return u, nil
	}
	ip, _ := netip.ParseAddr(u.Hostname())
	if u.Scheme == "http" && (u.Hostname() == "localhost" || ip.IsLoopback()) {
		return u, nil
	}
	return nil, fmt.Errorf("command-signals: %q is not https, and a token would go over the network in clear", raw)
}

func (c Client) token(inv commands.Invocation) (string, error) {
	raw, ok := inv.Env(TokenVariable)
	if !ok && c.TokenFile != "" {
		b, err := os.ReadFile(c.TokenFile)
		if err != nil {
			return "", fmt.Errorf("the token of the operator: %w", err)
		}
		raw = string(b)
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("no token of an operator: set %[1]s, or tokenFile of the row command-signals; for a sign-in, %[1]s=$(aiopsctl token)", TokenVariable)
	}
	if strings.ContainsFunc(raw, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", errors.New("the token of the operator is no token: it holds a space or a character that is not ASCII")
	}
	return raw, nil
}

// http is the client of a call, with the TLS here where it is set.
func (c Client) http(here *tls.Config) (*http.Client, error) {
	h := dialer.Client(c.Dial, callWait)
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if here != nil {
		dialer.TLS(h, here)
		return h, nil
	}
	if c.CAFile == "" {
		return h, nil
	}
	b, err := os.ReadFile(c.CAFile)
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(b) {
		return nil, fmt.Errorf("%s holds no certificate in PEM", c.CAFile)
	}
	dialer.Trust(h, roots)
	return h, nil
}

// Call makes one call of the route path, whose segments are escaped, with in as its JSON body where
// it is not nil, and reads the answer into out where that is not nil. It follows no redirect, which
// could take the token elsewhere.
func (c Client) Call(ctx context.Context, inv commands.Invocation, method, path string, query url.Values, in, out any) error {
	at, _ := inv.Env(URLVariable)
	var here *tls.Config // of the process on this home
	if at = cmp.Or(at, c.URL); at == "" {
		address, der, err := wire.ReadAdmin(filepath.Join(inv.Home, reload.RunDir))
		if err != nil {
			return fmt.Errorf("no address of a site: set %s to that of its internal listener, or url of the row command-signals, or run the command on the home of a running site: %w", URLVariable, err)
		}
		at, here = "https://"+address, wire.Only(der)
	}
	base, err := Address(at)
	if err != nil {
		return err
	}
	token, err := c.token(inv)
	if err != nil {
		return err
	}
	var body []byte
	if in != nil {
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	to := base.JoinPath(root + path)
	to.RawQuery = query.Encode()
	r, err := http.NewRequestWithContext(ctx, method, to.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	r.Header.Set("Authorization", "Bearer "+token)
	if in != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	h, err := c.http(here)
	if err != nil {
		return err
	}
	defer h.CloseIdleConnections()
	got, err := h.Do(r)
	if err != nil {
		return err
	}
	defer func() { _ = got.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(got.Body, maxAnswer+1))
	switch {
	case err != nil:
		return err
	case len(answer) > maxAnswer:
		return fmt.Errorf("the answer of %s is larger than %d bytes", base.Host, maxAnswer)
	case got.StatusCode/100 != 2:
		return refused(got, answer)
	case out == nil:
		return nil
	}
	if err := json.Unmarshal(answer, out); err != nil {
		return fmt.Errorf("%s answers what is not of the routes of signals: %w", base.Host, err)
	}
	return nil
}

// refused is an answer that did nothing: that of the route, or of the server before it.
func refused(got *http.Response, answer []byte) error {
	var said struct{ Error string }
	if json.Unmarshal(answer, &said) == nil && said.Error != "" {
		return fmt.Errorf("%s: %s", got.Status, said.Error)
	}
	text := strings.TrimSpace(string(answer[:min(len(answer), 300)]))
	switch got.StatusCode {
	case http.StatusUnauthorized:
		text = "the site does not know the token of the operator, or it has expired"
	case http.StatusForbidden:
		text = "the operator lacks the permission secrets.write"
	case http.StatusNotFound:
		text = "the address is not that of the internal listener of a site that takes signals"
	}
	return fmt.Errorf("%s: %s", got.Status, text)
}
