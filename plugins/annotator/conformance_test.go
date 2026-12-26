// SPDX-License-Identifier: Apache-2.0

package annotator_test

import (
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/annotator"
	"github.com/mutex-solutions/aiops-platform/sdk/def/annotations/v0/conformance"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	eventsfake "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/fake"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// server answers as the annotation API of the dashboard server does, for one organisation for each
// token. test/dashboards holds the same row to the pinned server itself.
type server struct {
	*httptest.Server
	mu    sync.Mutex
	kept  map[string][]*mark // by the tenant whose token it is
	calls []string
	down  bool
	odd   bool // it refuses each annotation
	last  int64
}

type mark struct {
	ID      int64    `json:"id"`
	Time    int64    `json:"time"`
	TimeEnd int64    `json:"timeEnd"`
	Tags    []string `json:"tags"`
	Text    string   `json:"text"`
}

const tokenOf = "token-of-"

func newServer(t *testing.T) *server {
	s := &server{kept: map[string][]*mark{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

func (s *server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, r.Method+" "+r.URL.Path)
	org, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "+tokenOf)
	say := func(code int, v any) { w.WriteHeader(code); _ = json.NewEncoder(w).Encode(v) }
	if s.down {
		say(http.StatusServiceUnavailable, map[string]string{"message": "down, " + r.Header.Get("Authorization")})
		return
	}
	if !ok {
		say(http.StatusUnauthorized, map[string]string{"message": "Invalid API key " + r.Header.Get("Authorization")})
		return
	}
	var m mark
	if r.Method != http.MethodGet {
		if b, _ := io.ReadAll(r.Body); json.Unmarshal(b, &m) != nil || m.Text == "" {
			say(http.StatusBadRequest, map[string]string{"message": "text field should not be empty"})
			return
		}
		if tags, _ := json.Marshal(m.Tags); len(tags) > 500 || s.odd { // tags_length of its configuration
			say(http.StatusBadRequest, map[string]string{"message": "Failed to save annotation"})
			return
		}
	}
	id, _ := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/api/annotations/"), 10, 64)
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/annotations":
		out := []*mark{}
		for _, k := range s.kept[org] {
			if tagged(k.Tags, r.URL.Query()["tags"]) {
				out = append(out, k)
			}
		}
		say(http.StatusOK, out)
	case r.Method == http.MethodPost && r.URL.Path == "/api/annotations":
		s.last++
		m.ID = s.last
		s.kept[org] = append(s.kept[org], &m)
		say(http.StatusOK, map[string]any{"id": m.ID, "message": "Annotation added"})
	case r.Method == http.MethodPut && id != 0:
		for _, k := range s.kept[org] {
			if k.ID == id {
				m.ID = id
				*k = m
				say(http.StatusOK, map[string]string{"message": "Annotation updated"})
				return
			}
		}
		say(http.StatusNotFound, map[string]string{"message": "Annotation not found"})
	default:
		say(http.StatusNotFound, map[string]string{"message": "Not found"})
	}
}

// tagged reports whether the server finds an annotation of these tags by all that a query asks for. It keeps a:b as
// the value b of the key a, takes each tag of the key for a query of a alone, and wants as many tags as were asked
// for: one with a and a:b is not found by a. Nor is one by a:b:c (TestTheAnnotatorOnThePinnedServer).
func tagged(tags, asked []string) bool {
	if slices.ContainsFunc(asked, func(tag string) bool { return strings.Count(tag, ":") > 1 }) {
		return false
	}
	n := 0
	for _, tag := range tags {
		key, _, _ := strings.Cut(tag, ":")
		if slices.Contains(asked, tag) || slices.Contains(asked, key) {
			n++
		}
	}
	return n == len(asked)
}

func (s *server) away(down bool) { s.mu.Lock(); defer s.mu.Unlock(); s.down = down }

func (s *server) refuses(odd bool) { s.mu.Lock(); defer s.mu.Unlock(); s.odd = odd }

func (s *server) called() []string { s.mu.Lock(); defer s.mu.Unlock(); return slices.Clone(s.calls) }

//kernelcheck:allow-var a compiled pattern, which nothing writes
var anchor = regexp.MustCompile(`(?s)^(.*)\n<a href="([^"<>]*)">[^<>]*</a>$`)

// shown is what a person of the tenant sees.
func (s *server) shown(tenant string) (out []conformance.Shown) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range s.kept[tenant] {
		x := conformance.Shown{At: time.UnixMilli(k.Time).UTC(), Text: k.Text, Tags: k.Tags}
		if k.TimeEnd != k.Time {
			x.Until = time.UnixMilli(k.TimeEnd).UTC()
		}
		if m := anchor.FindStringSubmatch(k.Text); m != nil {
			x.Text, x.Link = m[1], html.UnescapeString(m[2])
		}
		if strings.ContainsAny(x.Text, "<>") {
			x.Text = "MARKUP: " + x.Text // which a browser would not show as text
		}
		x.Text = html.UnescapeString(x.Text)
		out = append(out, x)
	}
	return out
}

// needs mounts the fakes of what the row needs, with a token for each of the tenants.
func needs(root *kernel.Root, now func() time.Time, tenants ...string) (*piifake.Fake, *secretsfake.Fake, *eventsfake.Fake, *jobsfake.Fake) {
	_, dial := dialerfake.New()
	scrub, scrubs := piifake.New()
	outbox, relay := eventsfake.New()
	queue, work := jobsfake.NewWith(now)
	held, keeps := secretsfake.New()
	held.Modules(func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{Scope: annotator.ID}, true
	})
	for _, tenant := range tenants {
		held.Seed(tenant, annotator.ID, "", "annotation-token", []byte(tokenOf+tenant+"\n")) // as a file of a person ends
	}
	kerneltest.Mount(root, dial, scrubs, relay, work, keeps)
	return scrub, held, outbox, queue
}

func TestConformance(t *testing.T) { conformance.Run(t, MountAnnotations) }

// MountAnnotations is the mount that step 5 of plugin check looks up by its name: the row itself, over
// HTTP to a server that answers as the dashboard server does.
func MountAnnotations(t *testing.T) *conformance.Env {
	root, s := kerneltest.New(t), newServer(t)
	needs(root, time.Now, "acme", "globex")
	fiber := root.Plugin(annotator.Plugin, map[string]any{"url": s.URL})
	if err := fiber.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return &conformance.Env{Root: root, Provider: fiber, Shown: s.shown, Away: s.away}
}
