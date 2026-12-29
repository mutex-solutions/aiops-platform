// SPDX-License-Identifier: Apache-2.0

// Package site is the call of the route /v1/ask that the command ask makes: where the site is, who
// asks, and the events of the answer.
package site

import (
	"bufio"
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

	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
)

// The environment of a call, as for each command that calls a site. The token is that of an identity
// provider of the site, and is in no flag, since the arguments of a process are for every user of the
// host to read.
const (
	URLVariable   = "AIOPS_API_URL"
	TokenVariable = "AIOPS_API_TOKEN"
)

// maxEvent is the most bytes of one event: a step holds what the model saw of one result.
const maxEvent = 8 << 20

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
		return nil, fmt.Errorf("command-ask: %q is no address of a site, such as https://aiops.example.com", raw)
	case u.Scheme == "https":
		return u, nil
	}
	ip, _ := netip.ParseAddr(u.Hostname())
	if u.Scheme == "http" && (u.Hostname() == "localhost" || ip.IsLoopback()) {
		return u, nil
	}
	return nil, fmt.Errorf("command-ask: %q is not https, and a token would go over the network in clear", raw)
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
		return "", fmt.Errorf("no token: set %s, or tokenFile of the row command-ask", TokenVariable)
	}
	if strings.ContainsFunc(raw, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", errors.New("the token is none: it holds a space or a character that is not ASCII")
	}
	return raw, nil
}

// Ask makes one request of the route and hands the id of the run to began, once the site has said it, and each
// step to step. It returns the id too, also with an error, and the result at the end of the run, nil for a DELETE.
// It follows no redirect, which would carry the question elsewhere.
func (c Client) Ask(ctx context.Context, inv commands.Invocation, method, path string, body any, began func(run string), step func(*harnesses.Written)) (run string, end *harnesses.Result, err error) {
	at, _ := inv.Env(URLVariable)
	if at = cmp.Or(at, c.URL); at == "" {
		return "", nil, fmt.Errorf("no address of a site: set %s, or url of the row command-ask", URLVariable)
	}
	base, err := Address(at)
	if err != nil {
		return "", nil, err
	}
	token, err := c.token(inv)
	if err != nil {
		return "", nil, err
	}
	var in io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return "", nil, err
		}
		in = bytes.NewReader(b)
	}
	r, err := http.NewRequestWithContext(ctx, method, base.JoinPath(path).String(), in)
	if err != nil {
		return "", nil, err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "text/event-stream")
	r.Header.Set("Authorization", "Bearer "+token)
	h := dialer.Client(c.Dial, 0) // the run has a deadline, and the site gives a sign of life
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	defer h.CloseIdleConnections()
	got, err := h.Do(r)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = got.Body.Close() }()
	if method == http.MethodDelete && got.StatusCode == http.StatusNoContent {
		return "", nil, nil
	}
	if got.StatusCode != http.StatusOK || !strings.HasPrefix(got.Header.Get("Content-Type"), "text/event-stream") {
		return "", nil, refused(got)
	}
	events := bufio.NewScanner(got.Body)
	events.Buffer(make([]byte, 0, 64<<10), maxEvent)
	name := ""
	for events.Scan() {
		field, value, _ := strings.Cut(events.Text(), ": ")
		switch field {
		case "event":
			name = value
			continue
		case "data":
		default:
			continue
		}
		var is struct{ Run, Error string }
		switch name {
		case "run":
			if err = json.Unmarshal([]byte(value), &is); err == nil {
				run = is.Run
				began(run)
			}
		case "step":
			s := &harnesses.Written{}
			if err = json.Unmarshal([]byte(value), s); err == nil {
				step(s)
			}
		case "error":
			if err = json.Unmarshal([]byte(value), &is); err == nil {
				err = errors.New(is.Error)
			}
			return run, nil, err
		case "end":
			end = &harnesses.Result{}
			return run, end, json.Unmarshal([]byte(value), end)
		}
		if err != nil {
			return run, nil, fmt.Errorf("%s sends what is no event of a run: %w", base.Host, err)
		}
	}
	return run, nil, cmp.Or(events.Err(), errors.New("the site ended the answer before the run"))
}

// refused is an answer that is no stream: that of the route, or of the server before it.
func refused(got *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(got.Body, 300))
	text := strings.TrimSpace(string(b))
	switch got.StatusCode {
	case http.StatusUnauthorized:
		text = "the site does not know the token, or it has expired"
	case http.StatusForbidden:
		text = "you lack the permission chat.ask"
	case http.StatusNotFound:
		if !strings.Contains(text, "run") {
			text = "the site answers no questions, or the address is that of something else"
		}
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		if after := got.Header.Get("Retry-After"); after != "" {
			text += "; try again in " + after + " s"
		}
	}
	return fmt.Errorf("%s: %s", got.Status, text)
}
