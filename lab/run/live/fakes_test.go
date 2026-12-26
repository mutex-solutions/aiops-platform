// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// The tokens of the two credentials of the read tools.
const (
	storesToken  = "token-of-the-stores"
	clusterToken = "token-of-the-cluster"
)

const revision = "c93e56b88723044caa5fb44d752795e41f7a0cc8"

// line is one of the logs store, with the fields beside its text.
type line struct {
	at     time.Time
	text   string
	fields map[string]string
}

// stores is the gateway with the metrics, the logs and the traces behind it, the API server of the cluster
// and the server of the model, each at the paths and with the credential that the runner has for it. A line
// that a program of the estate appends to the file lines is in the logs.
type stores struct {
	*httptest.Server
	file string // of the lines that the stand-ins of kubectl and of the host write

	mu      sync.Mutex
	lines   []line
	labels  map[string][]string // of the metrics
	objects string              // of the cluster
	events  string
	version string
	away    int    // so many answers are a 503
	old     string // a line that the first query of a model gets, and no search of the runner

	// The incidents of a product with no harness: one on each file fault-<name> of the estate.
	estate    string
	incidents []*incidents.Record
	also      *incidents.Record // opens with the first of them, nil for none
}

// product looks at the estate as the rules of a site would.
func (s *stores) product() {
	files, _ := filepath.Glob(filepath.Join(s.estate, "fault-*"))
	for _, r := range s.incidents {
		if r.Title == "kept" {
			continue
		}
		if i := slices.Index(files, r.Title); i >= 0 && !r.State.Ended() {
			files = slices.Delete(files, i, i+1)
		} else {
			r.State = incidents.Resolved
		}
	}
	for _, f := range files {
		key, _ := entity.Parse("workload:shop-east/shop/Deployment/" + filepath.Base(f))
		id := fmt.Sprintf("i-%d", len(s.incidents)+1)
		s.incidents = append(s.incidents, &incidents.Record{Incident: incidents.Incident{ID: id, Key: key}, State: incidents.Open, Title: f, Policy: "on-demand", Opened: time.Now(),
			Members: []incidents.Alert{{RuleID: "workload-down", Joined: time.Now(), Firing: true}}})
		if s.also != nil {
			s.incidents, s.also = append(s.incidents, s.also), nil
		}
	}
}

func newStores(t testing.TB) *stores {
	s := &stores{file: filepath.Join(t.TempDir(), "lines"), labels: map[string][]string{"cluster": {"shop-east"}, "workload": {"checkout", "orders"}}, objects: `{"items":[{"metadata":{"name":"orders"}}]}`, events: `{"items":[]}`, version: "0.35.0"}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

func (s *stores) write(text string) { s.add(line{at: time.Now(), text: text}) }

func (s *stores) add(l line) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lines = append(s.lines, l)
}

// one label and a filter of the lines, or of the fields: the two forms that the runner asks in.
var (
	ofLines  = regexp.MustCompile(`^\{app=~"\.\+"\} \|~ (".*")$`)
	ofFields = regexp.MustCompile(`^\{app=~"\.\+"\} \| unit =~ (".*?[^\\]") or identifier =~ `)
)

func (s *stores) query(q string) (func(line) bool, error) {
	if q == `{app="shop"}` { // of the model
		return func(l line) bool { return l.fields == nil && !strings.Contains(l.text, "nothing to change") }, nil
	}
	for i, form := range []*regexp.Regexp{ofLines, ofFields} {
		m := form.FindStringSubmatch(q)
		if m == nil {
			continue
		}
		pattern, err := strconv.Unquote(m[1])
		if err != nil {
			return nil, err
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil, err
		}
		if i == 0 {
			return func(l line) bool { return re.MatchString(l.text) }, nil
		}
		return func(l line) bool {
			for _, v := range l.fields {
				if at := re.FindStringIndex(v); at != nil && at[0] == 0 && at[1] == len(v) { // the store anchors it
					return true
				}
			}
			return false
		}, nil
	}
	return nil, fmt.Errorf("a query of no form: %s", q)
}

func (s *stores) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path, q := r.URL.Path, r.URL.Query()
	token := storesToken
	if strings.HasPrefix(path, "/v1/incidents") {
		token = "of-a-viewer"
	}
	if strings.HasPrefix(path, "/api/v1/") || strings.HasPrefix(path, "/apis/") {
		token = clusterToken
	}
	open := path == "/v1/models" || path == "/version"
	switch {
	case s.away > 0:
		s.away--
		http.Error(w, "away", http.StatusServiceUnavailable)
		return
	case !open && r.Header.Get("Authorization") != "Bearer "+token:
		http.Error(w, "who are you", http.StatusUnauthorized)
		return
	}
	say := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	data := func(v any) { say(map[string]any{"status": "success", "data": v}) }
	names := func(of map[string][]string) (out []string) {
		for k := range of {
			out = append(out, k)
		}
		slices.Sort(out)
		return out
	}
	value := func(p string) string { return strings.TrimSuffix(strings.TrimPrefix(path, p), "/values") }
	switch {
	case path == "/v1/incidents":
		s.product()
		out := []incidents.Record{}
		for _, i := range slices.Backward(s.incidents) {
			if q.Get("open") != "true" || !i.State.Ended() {
				short := *i
				short.Members = nil
				out = append(out, short)
			}
		}
		say(map[string]any{"incidents": out})
	case strings.HasPrefix(path, "/v1/incidents/"):
		for _, i := range s.incidents {
			if i.ID == strings.TrimPrefix(path, "/v1/incidents/") {
				say(i)
			}
		}
	case path == "/v1/models":
		say(map[string]any{"data": []any{map[string]string{"id": "one/a-27b@" + revision}, map[string]string{"id": "two/b-31b@" + revision}}})
	case path == "/version":
		say(map[string]string{"version": s.version})
	case path == "/prometheus/api/v1/labels":
		data(names(s.labels))
	case strings.HasPrefix(path, "/prometheus/api/v1/label/"):
		data(s.labels[value("/prometheus/api/v1/label/")])
	case path == "/loki/api/v1/labels":
		data([]string{"app"})
	case path == "/loki/api/v1/label/app/values":
		data([]string{"shop"})
	case path == "/loki/api/v1/query_range":
		has, err := s.query(q.Get("query"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		all := slices.Clone(s.lines)
		if q.Get("query") == `{app="shop"}` && s.old != "" {
			all, s.old = append(all, line{at: time.Now(), text: s.old}), ""
		}
		if b, err := os.ReadFile(s.file); err == nil {
			for text := range strings.Lines(string(b)) {
				all = append(all, line{at: time.Now(), text: strings.TrimSpace(text)})
			}
		}
		streams := []any{}
		for _, l := range all {
			if has(l) { // the store puts the fields of a line among the labels of its stream
				of := map[string]string{"app": "shop"}
				maps.Copy(of, l.fields)
				streams = append(streams, map[string]any{"stream": of, "values": [][]string{{strconv.FormatInt(l.at.UnixNano(), 10), l.text}}})
			}
		}
		data(map[string]any{"resultType": "streams", "result": streams})
	case path == "/api/search":
		say(map[string]any{"traces": []any{map[string]string{"traceID": "1"}}})
	case path == "/api/v1/events":
		_, _ = w.Write([]byte(s.events))
	case token == clusterToken && slices.Contains(listed, path):
		_, _ = w.Write([]byte(s.objects))
	default:
		http.NotFound(w, r)
	}
}

// config is a file of settings as a test changes it.
type config map[string]any

func put1(t testing.TB, dir, name, text string) string {
	t.Helper()
	put(t, filepath.Join(dir, name), text+"\n", 0o600)
	return filepath.Join(dir, name)
}

// newSettings are those of an estate with a cluster, whose git and kubectl write down what they are asked,
// and of two arms.
func newSettings(t testing.TB, dir string, s *stores) config {
	t.Helper()
	bin := filepath.Join(dir, "bin")
	put(t, filepath.Join(bin, "git"), "#!/bin/sh\necho \"git $*\" >> "+dir+"/calls\n", 0o755)
	// deployment/worker -- /shop note <text> writes a line of the shop.
	put(t, filepath.Join(bin, "kubectl"), "#!/bin/sh\necho \"kubectl $*\" >> "+dir+"/calls\n[ \"$7\" != note ] || echo \"$8\" >> "+s.file+"\n", 0o755)
	program := func(name string) string {
		put(t, filepath.Join(bin, name), "#!/bin/sh\necho \""+name+" $*\" >> "+dir+"/calls\n[ ! -e "+dir+"/"+name+"-$1-fails ]\n", 0o755)
		return filepath.Join(bin, name)
	}
	arm := func(name, repository string, shut bool) map[string]any {
		return map[string]any{"name": name, "bind": []string{program("bind"), repository}, "server": s.URL + "/v1", "noEgress": shut,
			"model": map[string]string{"repository": repository, "revision": revision, "licence": "Apache-2.0", "quantisation": "none", "server": "vLLM", "serverVersion": "0.35.0"}}
	}
	return config{
		"version":  1,
		"product":  map[string]any{"commit": strings.Repeat("a1", 20), "digest": "sha256:" + strings.Repeat("b2", 32), "harness": map[string]string{"id": "aiops/harness-native", "version": "0.1.0"}},
		"api":      map[string]any{"url": s.URL, "token": put1(t, dir, "viewer", "of-a-viewer")},
		"stores":   map[string]any{"url": s.URL, "token": put1(t, dir, "stores", storesToken), "metrics": "/prometheus"},
		"database": put1(t, dir, "database", "postgres://nobody@localhost:1/none"),
		"cluster":  map[string]any{"url": s.URL, "token": put1(t, dir, "reader", clusterToken), "tree": dir + "/shop.git", "path": bin},
		"egress":   []string{program("egress")},
		"arms":     []any{arm("default", "one/a-27b", false), arm("open", "two/b-31b", true)},
		"waits":    map[string]string{"alert": "20s", "run": "30s", "settle": "400ms", "quiet": "20s", "probe": "5s", "poll": "50ms"},
	}
}

func (c config) write(t testing.TB, dir string) string {
	t.Helper()
	b, err := yaml.Marshal(map[string]any(c))
	if err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(dir, "site.yaml"), string(b), 0o600)
	return filepath.Join(dir, "site.yaml")
}
