// SPDX-License-Identifier: Apache-2.0

// Package site is the call of the management API of a fleet that each command of command-fleet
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

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
)

// The environment of a call. The token is that of an identity provider of the site, and is in no
// flag, since the arguments of a process are for every user of the host to read.
const (
	URLVariable   = "AIOPS_API_URL"
	TokenVariable = "AIOPS_API_TOKEN"
)

const (
	callWait  = 2 * time.Minute // a publication composes for the whole fleet
	maxAnswer = 32 << 20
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
		return nil, fmt.Errorf("command-fleet: %q is no address of a site, such as https://aiops.example.com", raw)
	case u.Scheme == "https":
		return u, nil
	}
	ip, _ := netip.ParseAddr(u.Hostname())
	if u.Scheme == "http" && (u.Hostname() == "localhost" || ip.IsLoopback()) {
		return u, nil
	}
	return nil, fmt.Errorf("command-fleet: %q is not https, and a token would go over the network in clear", raw)
}

// token returns the token of the operator, from the environment or the file.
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
		return "", fmt.Errorf("no token of an operator: set %s, or tokenFile of the row command-fleet", TokenVariable)
	}
	if strings.ContainsFunc(raw, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", errors.New("the token of the operator is no token: it holds a space or a character that is not ASCII")
	}
	return raw, nil
}

// Call makes one call of the API in the JSON form of its protocol: the message as the body of a
// POST, and an error as a code and a text. It follows no redirect, which would lose the message.
func (c Client) Call(ctx context.Context, inv commands.Invocation, method string, in, out proto.Message) error {
	at, _ := inv.Env(URLVariable)
	if at = cmp.Or(at, c.URL); at == "" {
		return fmt.Errorf("no address of a site: set %s, or url of the row command-fleet", URLVariable)
	}
	base, err := Address(at)
	if err != nil {
		return err
	}
	token, err := c.token(inv)
	if err != nil {
		return err
	}
	body, err := protojson.Marshal(in)
	if err != nil {
		return err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, base.JoinPath(method).String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Connect-Protocol-Version", "1")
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
	if err != nil {
		return err
	}
	if len(answer) > maxAnswer {
		return fmt.Errorf("the answer of %s is larger than %d bytes", base.Host, maxAnswer)
	}
	if got.StatusCode != http.StatusOK {
		return refused(got, answer)
	}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(answer, out); err != nil {
		return fmt.Errorf("%s answers what is no message of aiops.fleet.v1: %w", base.Host, err)
	}
	return nil
}

// refused is an answer that is no reply: that of the API, or of the server before it.
func refused(got *http.Response, answer []byte) error {
	var said struct{ Code, Message string }
	if json.Unmarshal(answer, &said) == nil && said.Code != "" {
		return fmt.Errorf("%s: %s", said.Code, said.Message)
	}
	text := strings.TrimSpace(string(answer[:min(len(answer), 300)]))
	switch got.StatusCode {
	case http.StatusUnauthorized:
		text = "the site does not know the token of the operator, or it has expired"
	case http.StatusForbidden:
		text = "the operator lacks the permission: fleet.view to read and fleet.write to change"
	case http.StatusNotFound:
		text = "the site has no fleet, or the address is that of something else"
	}
	return fmt.Errorf("%s: %s", got.Status, text)
}

// Do is Call for one that answers nothing, and says what was done.
func (c Client) Do(ctx context.Context, inv commands.Invocation, method string, in, out proto.Message, said string) error {
	if err := c.Call(ctx, inv, method, in, out); err != nil {
		return err
	}
	_, err := fmt.Fprintln(inv.Err, said)
	return err
}
