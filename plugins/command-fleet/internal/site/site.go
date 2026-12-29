// SPDX-License-Identifier: Apache-2.0

// Package site is the call of the management API of a fleet that each command of command-fleet
// makes: where the site is, who asks, and what an answer says.
package site

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/signin"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
)

const (
	callWait  = 2 * time.Minute // a publication composes for the whole fleet
	maxAnswer = 32 << 20
)

// Client calls one site, whose address and token are those of signin.
type Client struct{ signin.Site }

// Call makes one call of the API in the JSON form of its protocol: the message as the body of a
// POST, and an error as a code and a text. It follows no redirect, which would lose the message.
func (c Client) Call(ctx context.Context, inv commands.Invocation, method string, in, out proto.Message) error {
	base, token, err := c.Caller(ctx, inv)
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
