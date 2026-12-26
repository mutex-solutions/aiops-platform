// SPDX-License-Identifier: Apache-2.0

package senders

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	signalingestremote "github.com/mutex-solutions/aiops-platform/examples/signal-ingest-remote"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
)

// sample is the sample sender of the first release (00-decisions.md section 7.1, leg C): it tries again
// where the answer is a 5xx, and takes every other one for the end of the matter, as some services do.
func (s *site) sample(path string, payload []byte) {
	for range 5 {
		q, err := http.NewRequestWithContext(s.Context(), http.MethodPost, s.url+path, bytes.NewReader(payload))
		if err != nil {
			s.Error(err)
			return
		}
		q.Header.Set("Authorization", "Bearer "+s.token)
		res, err := http.DefaultClient.Do(q)
		if err != nil {
			s.Error(err)
			return
		}
		res.Body.Close()
		if res.StatusCode < 500 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// An alarm of the sample sender comes through while the platform takes no more, since the route of its
// parser asks for 503, and its end is that of the same alarm. On a route with the usual 429 it is lost.
func TestTheSampleSender(t *testing.T) {
	s := newSite(t, signalingestremote.Plugin)
	raised, err := os.ReadFile(filepath.Join("..", "..", "examples", "signal-ingest-remote", "fixtures", "signals", "raised.json"))
	if err != nil {
		t.Fatal(err)
	}
	s.redelivers("sample-alarms", http.StatusServiceUnavailable, 10*time.Second, func() { go s.sample("sample-alarms", raised) })
	if g := s.reads("sample-alarms"); g.Signals[0].State != signals.Firing || g.Signals[0].Canonical["service"] != "cart" {
		t.Errorf("the row reads %+v", g.Signals[0])
	}
	cleared := bytes.Replace(raised, []byte("alarm.raised"), []byte("alarm.cleared"), 1)
	s.sample("sample-alarms", cleared)
	if g := s.reads("sample-alarms"); g.Signals[0].State != signals.Resolved || g.Signals[0].SourceID != "42" {
		t.Errorf("the end of the alarm is read as %+v", g.Signals[0])
	}

	lost := newSite(t, signalingestremote.Plugin)
	lost.f.Busy("acme", true)
	lost.sample("alert-webhook", raised)
	lost.f.Busy("acme", false)
	if all := lost.deliveries(); len(all) != 1 || all[0].code != http.StatusTooManyRequests || lost.f.Held("acme") != 0 {
		t.Errorf("behind a 429 the sender made the requests\n%s\nand %d payloads are kept, want one request and none", lost.said(), lost.f.Held("acme"))
	}
}
