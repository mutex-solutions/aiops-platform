// SPDX-License-Identifier: Apache-2.0

// Package site is the call of the routes /v1/incidents that each command of command-incident makes:
// where the site is, who asks, and what an answer says.
package site

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/signin"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
)

const (
	callWait  = time.Minute
	maxAnswer = 32 << 20
)

// Client calls one site, whose address and token are those of signin.
type Client struct{ signin.Site }

// Call makes one request of the path below /v1/incidents, with in as its body where there is one, and
// reads the answer into out. It follows no redirect, which would carry the token elsewhere.
func (c Client) Call(ctx context.Context, inv commands.Invocation, method, path string, query url.Values, in, out any) error {
	return c.call(ctx, inv, method, "/v1/incidents", path, query, in, out)
}

// Change reads the ledger entry of an incident's suspect from the same site.
func (c Client) Change(ctx context.Context, inv commands.Invocation, id string, out any) error {
	return c.call(ctx, inv, http.MethodGet, "/v1/changes", "/"+url.PathEscape(id), nil, nil, out)
}

func (c Client) call(ctx context.Context, inv commands.Invocation, method, route, path string, query url.Values, in, out any) error {
	base, token, err := c.Caller(ctx, inv)
	if err != nil {
		return err
	}
	body := []byte(nil)
	if in != nil {
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	u := base.JoinPath(strings.TrimPrefix(route, "/") + path)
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
		return fmt.Errorf("%s answers what is none of %s: %w", base.Host, route, err)
	}
	return nil
}

// refused is an answer that is no success: that of the route, or of the server before it.
func refused(got *http.Response, answer []byte) error {
	var said struct{ Error string }
	text := strings.TrimSpace(string(answer[:min(len(answer), 300)]))
	switch _ = json.Unmarshal(answer, &said); {
	case said.Error != "":
		text = said.Error
	case got.StatusCode == http.StatusUnauthorized:
		text = "the site does not know the token, or it has expired"
	case got.StatusCode == http.StatusForbidden:
		text = "you lack the permission: incidents.view to read and incidents.act for the rest"
	case got.StatusCode == http.StatusNotFound:
		text = "the site has no incidents, or the address is that of something else"
	}
	if after := got.Header.Get("Retry-After"); after != "" {
		text += "; try again in " + after + " s"
	}
	return fmt.Errorf("%s: %s", got.Status, text)
}
