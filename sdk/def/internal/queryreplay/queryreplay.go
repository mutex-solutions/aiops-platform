// SPDX-License-Identifier: Apache-2.0

// Package queryreplay answers the calls of a query definition from exchanges that were
// written down, strictly: a call that no exchange holds is an error and never a guess
// (07-c4-plugin-sdk.md §8.1). The fakes and the suites of metricsquery and logsquery use it,
// and no server binary links it.
package queryreplay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/queryapi"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// Exchange is one call and the answer of the store.
type Exchange struct {
	queryapi.Call
	Status int    `json:"status"`
	Body   string `json:"body"`
}

// Asked is one call that reached the store, with the tenant of its context, or the
// Authorization header of a call over HTTP.
type Asked struct {
	queryapi.Call
	Tenant, Authorization string
}

// Repeats reports whether err holds the credential of a.
func (a Asked) Repeats(err error) bool {
	_, token, ok := strings.Cut(a.Authorization, " ")
	return ok && strings.Contains(err.Error(), token)
}

// Corpus is a file of exchanges. Source says where they come from.
type Corpus struct {
	Source    []string   `json:"source"`
	Exchanges []Exchange `json:"exchanges"`
}

// Read reads the file of a corpus.
func Read(file []byte) (Corpus, error) {
	var c Corpus
	err := json.Unmarshal(file, &c)
	return c, err
}

// Record sends each call of the corpus in file to the live store whose API is at base, and
// writes the file again with the answers. from says which server that is. AIOPS_ACC=1 asks for
// it (07-c4-plugin-sdk.md §8.1), and without it t is skipped.
func Record(t *testing.T, base, file, from string) {
	if os.Getenv("AIOPS_ACC") != "1" {
		t.Skip("AIOPS_ACC=1 records the corpus against a live store that holds its seed")
	}
	in, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	c, err := Read(in)
	if err != nil {
		t.Fatal(err)
	}
	for i := range c.Exchanges {
		e := &c.Exchanges[i]
		res, err := http.Get(base + e.Path + "?" + e.Params.Encode())
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		e.Status, e.Body = res.StatusCode, string(body)
	}
	c.Source = []string{"Recorded on " + time.Now().UTC().Format(time.DateOnly) + " from " + from + ", which held the samples of the seed file beside this one and nothing else.",
		"The samples are synthetic: they were written for this corpus and come from no system."}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := errors.Join(enc.Encode(c), os.WriteFile(file, out.Bytes(), 0o644)); err != nil {
		t.Fatal(err)
	}
}

// Store answers from its exchanges and keeps every call.
type Store struct {
	mu    sync.Mutex
	held  []Exchange
	calls []Asked
}

// Load adds exchanges. A later one takes the place of an earlier one with the same call.
func (s *Store) Load(ex ...Exchange) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.held = append(slices.Clone(ex), s.held...)
}

// Exchanges returns what s holds, for another store to load.
func (s *Store) Exchanges() []Exchange {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.held)
}

// Calls returns the calls in their order, those that no exchange holds included.
func (s *Store) Calls() []Asked {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

// Ask answers c.
func (s *Store) Ask(ctx context.Context, c queryapi.Call) (int, []byte, error) {
	return s.ask(ctx, c, "")
}

func (s *Store) ask(ctx context.Context, c queryapi.Call, authorization string) (int, []byte, error) {
	h, _ := tenants.FromContext(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, Asked{c, h.Tenant(), authorization})
	want := c.Params.Encode()
	i := slices.IndexFunc(s.held, func(e Exchange) bool { return e.Path == c.Path && e.Params.Encode() == want })
	if i < 0 {
		return 0, nil, fmt.Errorf("%w: no exchange holds the call %s?%s", queryapi.ErrUnavailable, c.Path, want)
	}
	return s.held[i].Status, []byte(strings.ReplaceAll(s.held[i].Body, echo, authorization)), nil
}

// Serve starts an HTTP server that answers from s below prefix and fails t on any other
// request. It returns its URL.
func (s *Store) Serve(t testing.TB, prefix string) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, ok := strings.CutPrefix(r.URL.Path, prefix)
		if !ok || r.Method != http.MethodGet {
			t.Errorf("the store was asked %s %s, want a GET below %s", r.Method, r.URL.Path, prefix)
		}
		status, body, err := s.ask(r.Context(), queryapi.Call{Path: path, Params: r.URL.Query()}, r.Header.Get("Authorization"))
		if err != nil {
			t.Error(err)
			status = http.StatusNotImplemented
		}
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// Refusal is an answer that is none to a query, and the error that a provider makes of it.
type Refusal struct {
	Status int
	Body   string
	Err    error
}

// echo in a body is where a store, or a proxy before it, repeats the Authorization header of the
// call.
const echo = "<authorization>"

// Refusals are the answers that no store gives on demand, so no corpus holds them.
var Refusals = []Refusal{
	{http.StatusUnauthorized, "no token in " + echo, queryapi.ErrDenied},
	{http.StatusForbidden, "", queryapi.ErrDenied},
	{http.StatusBadRequest, `{"status":"error","errorType":"bad_data","error":"bad header Authorization: ` + echo + `"}`, queryapi.ErrQuery},
	{http.StatusTooManyRequests, "too many outstanding requests of " + echo, queryapi.ErrBusy},
	{http.StatusMovedPermanently, "", queryapi.ErrUnavailable},
	{http.StatusNotFound, "404 page not found", queryapi.ErrUnavailable},
	{http.StatusInternalServerError, `{"status":"error","errorType":"internal","error":"a store of the ring failed for ` + echo + `"}`, queryapi.ErrUnavailable},
	{http.StatusServiceUnavailable, "", queryapi.ErrUnavailable},
	{http.StatusOK, "<html>sign in</html>", queryapi.ErrAnswer},
	{http.StatusOK, `{"status":"success","data":{"resultType":"str`, queryapi.ErrAnswer},
	{http.StatusOK, `{"status":"error","error":"half of it"}`, queryapi.ErrAnswer},
	{http.StatusOK, `{"status":"success","data":{"resultType":"table","result":[]}}`, queryapi.ErrAnswer},
	{http.StatusOK, `{"status":"success"}`, queryapi.ErrAnswer},
}
