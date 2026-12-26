// SPDX-License-Identifier: Apache-2.0

// Package engine is the client of GoAlert, read at v0.35.0, and what it makes of the methods of an
// on-call provider. Every call is one operation of Document over the GraphQL API of the engine, but for the
// beat of a heartbeat monitor, which is a plain POST. This file is the client; provider.go is the mapping,
// which the README of the plugin has in words.
package engine

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
)

// Document is every operation that the plugin asks for. An API key of the engine is bound to one document
// when it is made, and runs nothing else, so whoever makes the key gives it this text. A call names its
// operation and does not send the document, since the engine takes the one of the key.
const Document = `query AiopsWho($service: ID!) {
  service(id: $service) { id onCallUsers { userID userName stepNumber } }
}
query AiopsFind($service: ID!) {
  service(id: $service) { id }
  alerts(input: {filterByServiceID: [$service], sort: dateID, first: 1000}) { nodes { id metaValue(key: "aiops") } }
}
mutation AiopsPage($input: CreateAlertInput!) {
  createAlert(input: $input) { id }
}
query AiopsLook($page: Int!) {
  alert(id: $page) {
    status
    metaValue(key: "aiops")
    state { lastEscalation stepNumber repeatCount }
    service { escalationPolicy { repeat steps { stepNumber delayMinutes } } }
    recentEvents(input: {limit: 100}) { nodes { message } }
  }
}
mutation AiopsSet($page: Int!, $status: AlertStatus!) {
  updateAlerts(input: {alertIDs: [$page], newStatus: $status}) { id }
}
query AiopsMonitor($monitor: ID!) {
  heartbeatMonitor(id: $monitor) { href timeoutMinutes muted }
}
`

const (
	maxAnswer = 1 << 20 // the bytes of an answer
	maxReason = 300     // the bytes of what an error repeats of an answer
)

// client asks one engine for one tenant.
type client struct {
	http *http.Client
	// at returns the address that stands before the paths of the engine, and what a call says that got no
	// answer there.
	at  func() (base string, lost func(), err error)
	key func(context.Context) (string, error)
}

// ask runs one operation of Document, reads its data into out, and returns the time that the engine had,
// by which it counts its steps, or the zero time where the answer says none.
func (c *client) ask(ctx context.Context, operation string, variables map[string]any, out any) (now time.Time, err error) {
	key, err := c.key(ctx)
	if err != nil {
		return now, err
	}
	body, err := json.Marshal(map[string]any{"operationName": operation, "variables": variables})
	if err != nil {
		return now, err
	}
	res, text, err := c.post(ctx, "/api/graphql", key, body)
	if err != nil {
		return now, err
	}
	now, _ = http.ParseTime(res.Header.Get("Date"))
	var got struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	bad := json.Unmarshal(text, &got)
	reason := func() string {
		said := strings.TrimSpace(string(text))
		if bad == nil && len(got.Errors) > 0 {
			said = got.Errors[0].Message
		}
		said = strings.ToValidUTF8(secrets.Hide(said, key), "")
		return strings.ToValidUTF8(said[:min(len(said), maxReason)], "")
	}
	switch code := res.StatusCode; {
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return now, fmt.Errorf("the engine does not take the key (%d): it has expired, was deleted, or is none of this engine", code)
	case code >= 300 && code <= 399:
		return now, fmt.Errorf("the engine answers %d, a redirect, and none is followed: the endpoint is not the address that it has for itself", code)
	case code != http.StatusOK || bad == nil && len(got.Errors) > 0:
		return now, fmt.Errorf("the engine refuses %s (%d): %s", operation, code, reason())
	case bad != nil || json.Unmarshal(got.Data, out) != nil:
		return now, fmt.Errorf("the answer to %s is none of the engine: %s", operation, reason())
	}
	return now, nil
}

// beat beats a monitor. The engine asks for no key there: whoever knows the id of a monitor may beat it.
func (c *client) beat(ctx context.Context, monitor string) error {
	res, _, err := c.post(ctx, "/api/v2/heartbeat/"+url.PathEscape(monitor), "", nil)
	if err == nil && (res.StatusCode < 200 || res.StatusCode > 299) {
		err = fmt.Errorf("the engine does not take the beat: it answers %d", res.StatusCode)
	}
	return err
}

func (c *client) post(ctx context.Context, path, key string, body []byte) (*http.Response, []byte, error) {
	base, lost, err := c.at()
	if err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(body))
	if err != nil {
		return nil, nil, errors.New("the address of the engine makes no request")
	}
	req.Header.Set("User-Agent", "aiops-on-call-provider-external")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() == nil {
			lost()
		}
		var of *url.Error // whose text has the path, and so the id of a monitor
		if errors.As(err, &of) {
			err = of.Err
		}
		return nil, nil, cmp.Or(ctx.Err(), fmt.Errorf("the engine does not answer: %w", err))
	}
	defer res.Body.Close()
	text, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	switch {
	case err != nil:
		return nil, nil, cmp.Or(ctx.Err(), fmt.Errorf("the answer of the engine breaks off: %w", err))
	case len(text) > maxAnswer:
		return nil, nil, fmt.Errorf("the answer of the engine is larger than %d bytes", maxAnswer)
	}
	return res, text, nil
}
