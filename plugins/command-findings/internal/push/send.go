// SPDX-License-Identifier: Apache-2.0

package push

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// longest is the longest pause that the command chooses itself. A busy site says how long it wants.
const longest = 30 * time.Second

// errOver ends a push that would have to wait for longer than it may take.
var errOver = errors.New("the time of the push is over")

// sender posts payloads to the ingest route.
type sender struct {
	client *http.Client
	to     *url.URL
	token  string
}

// refusal is an answer that takes nothing, and that the same request would get again.
type refusal struct {
	status, says string
	all          bool // it is one to every payload: to the token or to the address
}

func (r refusal) Error() string { return strings.TrimSpace(r.status + ": " + r.says) }

// send posts p until the site takes it or the time is over. A busy site is asked again when it says
// (ADR-018 decision 5), and one that is away after a pause that grows. The site knows a payload that
// it has by its bytes, so one whose answer was lost is sent again with no harm.
func (s *sender) send(ctx context.Context, p payload) error {
	body := raw(p)
	for pause := time.Second; ; pause = min(2*pause, longest) {
		after, err := s.post(ctx, body)
		if err == nil {
			return nil
		}
		if no := new(refusal); errors.As(err, no) {
			return err
		}
		if after == 0 {
			after = pause
		}
		if !sleep(ctx, after) {
			return fmt.Errorf("%w: %w", errOver, err)
		}
	}
}

// post sends the body once. after is how long a busy site asks to wait, 0 where it does not say.
func (s *sender) post(ctx context.Context, body []byte) (after time.Duration, err error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, s.to.String(), bytes.NewReader(body))
	if err != nil {
		return 0, refusal{says: "the address is none"}
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+s.token)
	resp, err := s.client.Do(r)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
	says := strconv.Quote(strings.TrimSpace(string(b)))
	switch code := resp.StatusCode; {
	case code/100 == 2:
		return 0, nil
	case code == http.StatusTooManyRequests || code == http.StatusServiceUnavailable:
		return wait(resp.Header.Get("Retry-After"), time.Now()), fmt.Errorf("the site is busy: %s", resp.Status)
	case code >= 500:
		return 0, fmt.Errorf("%s: %s", resp.Status, says)
	case code == http.StatusUnauthorized:
		return 0, refusal{resp.Status, "the site does not take the token: was it revoked, and is it one of ingest-token create?", true}
	case code == http.StatusForbidden || code == http.StatusNotFound || code/100 == 3:
		return 0, refusal{resp.Status, says + " at the address of the ingest route", true}
	}
	return 0, refusal{resp.Status, says, false}
}

// wait reads a Retry-After, in seconds or as a date.
func wait(header string, now time.Time) time.Duration {
	if n, err := strconv.Atoi(header); err == nil && n > 0 {
		return time.Duration(min(n, 24*3600)) * time.Second
	}
	if t, err := http.ParseTime(header); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}
