// SPDX-License-Identifier: Apache-2.0

// Package site is what audit export asks of a site and the form of its answer: where the site is,
// who asks, and one page of a chain in JSON (ADR-066, the addition on P09).
package site

import (
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
)

// The environment of a call, as command-fleet has it. The token is that of an identity provider of
// the site, and is in no flag, since the arguments of a process are for every user of the host to
// read.
const (
	URLVariable   = "AIOPS_API_URL"
	TokenVariable = "AIOPS_API_TOKEN"
)

// PageSize is the events of one page. A record has at most 64 KiB, which JSON may write twice as
// long, so a page stays within maxAnswer.
const PageSize = 200

const (
	callWait  = time.Minute
	maxAnswer = 32 << 20
)

// Client asks one site. URL and TokenFile stand for what the environment does not say.
type Client struct {
	Dial           dialer.Dialer
	URL, TokenFile string
}

// Address reads the base address of a site. A token goes over TLS, or stays on this host.
func Address(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "":
		return nil, fmt.Errorf("command-audit: %q is no address of a site, such as https://aiops.example.com", raw)
	case u.Scheme == "https":
		return u, nil
	}
	ip, _ := netip.ParseAddr(u.Hostname())
	if u.Scheme == "http" && (u.Hostname() == "localhost" || ip.IsLoopback()) {
		return u, nil
	}
	return nil, fmt.Errorf("command-audit: %q is not https, and a token would go over the network in clear", raw)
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
		return "", fmt.Errorf("no token of an operator: set %s, or tokenFile of the row command-audit", TokenVariable)
	}
	if strings.ContainsFunc(raw, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", errors.New("the token of the operator is no token: it holds a space or a character that is not ASCII")
	}
	return raw, nil
}

// Page asks for the page of a chain behind the event after, and returns it on one line as the site
// wrote it. It follows no redirect, which could take the token elsewhere.
func (c Client) Page(ctx context.Context, inv commands.Invocation, path string, after int64) ([]byte, error) {
	at, _ := inv.Env(URLVariable)
	if at = cmp.Or(at, c.URL); at == "" {
		return nil, fmt.Errorf("no address of a site: set %s, or url of the row command-audit", URLVariable)
	}
	base, err := Address(at)
	if err != nil {
		return nil, err
	}
	token, err := c.token(inv)
	if err != nil {
		return nil, err
	}
	to := base.JoinPath(path)
	to.RawQuery = url.Values{"after": {strconv.FormatInt(after, 10)}, "limit": {strconv.Itoa(PageSize)}}.Encode()
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, to.String(), nil)
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+token)
	h := dialer.Client(c.Dial, callWait)
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	defer h.CloseIdleConnections()
	got, err := h.Do(r)
	if err != nil {
		return nil, err
	}
	defer func() { _ = got.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(got.Body, maxAnswer+1))
	if err != nil {
		return nil, err
	}
	if len(answer) > maxAnswer {
		return nil, fmt.Errorf("the answer of %s is larger than %d bytes", base.Host, maxAnswer)
	}
	text := strings.TrimSpace(string(answer))
	switch got.StatusCode {
	case http.StatusOK:
		if strings.Contains(text, "\n") {
			return nil, errors.New("the site answers more than one line")
		}
		return []byte(text), nil
	case http.StatusUnauthorized:
		text = "the site does not know the token of the operator, or it has expired"
	case http.StatusForbidden:
		text = "the operator lacks the permission to read this chain"
	case http.StatusNotFound:
		text = "the site serves no such chain at this address"
	}
	return nil, fmt.Errorf("%s: %q", got.Status, text[:min(len(text), 300)])
}

// hash is one of a page, in hexadecimal.
type hash [32]byte

func (h *hash) UnmarshalText(b []byte) error {
	if n, err := hex.Decode(h[:], b[:min(len(b), 64)]); err != nil || n != 32 || len(b) != 64 {
		return errors.New("a hash is no SHA-256 in hexadecimal")
	}
	return nil
}

type seal struct {
	Seq  int64 `json:"seq"`
	Hash hash  `json:"hash"`
}

// Read reads one page of a chain. It checks its form alone: audit.Verify checks what it says.
func Read(line []byte) (audit.Page, error) {
	var a struct {
		Tenant string `json:"tenant"`
		After  int64  `json:"after"`
		Prev   *hash  `json:"prev"`
		Events []struct {
			Seq    int64             `json:"seq"`
			At     time.Time         `json:"at"`
			Plugin string            `json:"plugin"`
			Row    string            `json:"row"`
			Actor  string            `json:"actor"`
			Action string            `json:"action"`
			Object string            `json:"object"`
			Detail map[string]string `json:"detail"`
			Digest hash              `json:"digest"`
		} `json:"events"`
		Checkpoints []seal `json:"checkpoints"`
		Head        *seal  `json:"head"`
	}
	if err := json.Unmarshal(line, &a); err != nil {
		return audit.Page{}, err
	}
	if a.Tenant == "" || a.Prev == nil || a.Head == nil {
		return audit.Page{}, errors.New("it names no tenant, no hash before it or no head")
	}
	p := audit.Page{Tenant: a.Tenant, After: a.After, Prev: *a.Prev, Head: audit.Checkpoint{Seq: a.Head.Seq, Hash: a.Head.Hash}}
	for _, e := range a.Events {
		p.Events = append(p.Events, audit.Event{Seq: e.Seq, At: e.At, Plugin: e.Plugin, Row: e.Row, Digest: e.Digest,
			Record: audit.Record{Actor: e.Actor, Action: e.Action, Object: e.Object, Detail: e.Detail}})
	}
	for _, c := range a.Checkpoints {
		p.Checkpoints = append(p.Checkpoints, audit.Checkpoint{Seq: c.Seq, Hash: c.Hash})
	}
	return p, nil
}
