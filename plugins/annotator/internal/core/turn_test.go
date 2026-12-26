// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
)

type ledger struct {
	changes.Changes
	read, resume chan struct{}
}

func (l ledger) Told(_ context.Context, id string) (changes.Candidate, error) {
	c := changes.Candidate{ID: id, Start: time.Unix(1, 0), Outcome: "degraded"}
	select {
	case <-l.read:
	default:
		c.Outcome = "synced"
		close(l.read)
		<-l.resume
	}
	return c, nil
}

type dashboard struct {
	secrets.Secrets
	writes []string
}

func (*dashboard) Get(context.Context, string) ([]byte, error) { return nil, nil }

func (*dashboard) Scrub(_ context.Context, s string) (string, error) { return s, nil }

func (d *dashboard) RoundTrip(r *http.Request) (*http.Response, error) {
	body := `[{"id":1,"tags":["key-change:c"]}]`
	if r.Method != http.MethodGet {
		defer r.Body.Close()
		var w wire
		if err := json.NewDecoder(r.Body).Decode(&w); err != nil {
			return nil, err
		}
		d.writes = append(d.writes, w.Text)
		body = `{}`
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestAnOlderOutcomeDoesNotReplaceANewerOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := ledger{read: make(chan struct{}), resume: make(chan struct{})}
		d := &dashboard{}
		r := row{cfg: &Config{URL: "https://dashboard.example.com"}, book: l, turn: make(chan struct{}, 1), pii: d, secrets: d, http: &http.Client{Transport: d}}
		b, err := json.Marshal(work{changes.TopicTold, json.RawMessage(`{"id":"c"}`)})
		if err != nil {
			t.Fatal(err)
		}
		ctx := tenantsfake.As(t.Context(), "acme")
		done := make(chan error, 2)
		run := func() { done <- r.annotate(ctx, jobs.Job{Payload: b}) }
		go run()
		<-l.read
		go run()
		synctest.Wait() // the second job has either written or is waiting for its turn
		close(l.resume)
		for range 2 {
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
		if len(d.writes) != 2 || !strings.Contains(d.writes[0], "synced") || !strings.Contains(d.writes[1], "degraded") {
			t.Errorf("the writes are %q, want synced then degraded", d.writes)
		}
	})
}

func TestAJobCanGiveUpItsWaitBeforeReading(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := row{turn: make(chan struct{}, 1)}
		r.turn <- struct{}{}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- r.annotate(ctx, jobs.Job{Payload: []byte(`{"payload":{}}`)}) }()
		synctest.Wait()
		cancel()
		if err := <-done; err != context.Canceled {
			t.Errorf("the waiting job returned %v, want cancellation", err)
		}
	})
}
