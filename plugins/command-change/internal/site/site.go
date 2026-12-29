// SPDX-License-Identifier: Apache-2.0

// Package site is the call of the routes /v1/changes and /v1/approvals that each command of command-change
// makes: where the site is, who asks, and what an answer says.
package site

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"

	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
)

// The environment of a call, as for each command that calls a site. The token is that of an identity
// provider of the site, and is in no flag, since the arguments of a process are for every user of the
// host to read.
const (
	URLVariable   = "AIOPS_API_URL"
	TokenVariable = "AIOPS_API_TOKEN"
)

const (
	callWait  = time.Minute
	maxAnswer = 32 << 20
	// maxRefusal has room for the reason of an executor, which the site cuts at 1,000 characters.
	maxRefusal = 4 << 10
)

// Client calls one site. URL and TokenFile stand for what the environment does not say.
type Client struct {
	Dial           dialer.Dialer
	URL, TokenFile string
}

// Address reads the base address of a site. A token goes over TLS, or stays on this host.
func Address(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "":
		return nil, fmt.Errorf("command-change: %q is no address of a site, such as https://aiops.example.com", raw)
	case u.Scheme == "https":
		return u, nil
	}
	ip, _ := netip.ParseAddr(u.Hostname())
	if u.Scheme == "http" && (u.Hostname() == "localhost" || ip.IsLoopback()) {
		return u, nil
	}
	return nil, fmt.Errorf("command-change: %q is not https, and a token would go over the network in clear", raw)
}

// token returns the token of the person, from the environment or the file.
func (c Client) token(inv commands.Invocation) (string, error) {
	raw, ok := inv.Env(TokenVariable)
	if !ok && c.TokenFile != "" {
		b, err := os.ReadFile(c.TokenFile)
		if err != nil {
			return "", fmt.Errorf("the token: %w", err)
		}
		raw = string(b)
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("no token: set %s, or tokenFile of the row command-change", TokenVariable)
	}
	if strings.ContainsFunc(raw, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", errors.New("the token is none: it holds a space or a character that is not ASCII")
	}
	return raw, nil
}

// Call makes one request of the path below /v1, with in as its body where there is one, and
// reads the answer into out. It follows no redirect, which would carry the token elsewhere.
func (c Client) Call(ctx context.Context, inv commands.Invocation, method, path string, query url.Values, in, out any) error {
	at, _ := inv.Env(URLVariable)
	if at = cmp.Or(at, c.URL); at == "" {
		return fmt.Errorf("no address of a site: set %s, or url of the row command-change", URLVariable)
	}
	base, err := Address(at)
	if err != nil {
		return err
	}
	token, err := c.token(inv)
	if err != nil {
		return err
	}
	body := []byte(nil)
	if in != nil {
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	u := base.JoinPath("v1" + path)
	u.RawQuery = query.Encode()
	r, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+token)
	h := dialer.Client(c.Dial, callWait)
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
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
		return fmt.Errorf("%s answers what is none of /v1%s: %w", base.Host, path, err)
	}
	return nil
}

// refused is an answer that is no success, in the words of the route or of the server before it.
func refused(got *http.Response, answer []byte) error {
	text := strings.TrimSpace(strings.ToValidUTF8(string(answer[:min(len(answer), maxRefusal)]), ""))
	switch got.StatusCode {
	case http.StatusUnauthorized:
		text = "the site does not know the token, or it has expired"
	case http.StatusForbidden:
		text += " (incidents.act asks for a change, incidents.view and approvals.read read, and approvals.decide decides)"
	}
	if after := got.Header.Get("Retry-After"); after != "" {
		text += "; try again in " + after + " s"
	}
	return fmt.Errorf("%s: %s", got.Status, text)
}
