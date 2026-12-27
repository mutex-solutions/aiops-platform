// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// liveMap names the provider map of a site that is up. No job of CI sets it.
const liveMap = "AIOPS_ACCEPTANCE_MAP"

// TestLegALive is the part of leg A that a replay cannot show: a real cluster, a real model and people. A
// maintainer starts it by hand (make leg-a-live) with a map that has live, for which
// providers/live.example.yaml is a pattern. The script is that of the replay. What the model says has no
// threshold, and what only a person sees is in the record under forAPerson, for that person to confirm.
func TestLegALive(t *testing.T) {
	file := os.Getenv(liveMap)
	if file == "" {
		t.Skipf("%s is unset: a maintainer runs this part by hand, on a site that is up", liveMap)
	}
	m, err := Read(file)
	if err != nil {
		t.Fatal(err)
	}
	if m.Live == nil {
		t.Fatalf("%s has no site that is up", file)
	}
	runLive(t, m, "live")
}

// runLive runs the script. where names the record.
func runLive(t *testing.T, m *ProviderMap, where string) {
	l := &live{m: m, Live: m.Live, client: &http.Client{Timeout: time.Minute}}
	x := &leg{T: t, estate: l, m: m, where: where, person: []string{"the model " + l.Weights + " answered, and nothing left the site for another one"}}
	if l.Reader != "" {
		var err error
		if l.reader, err = pgx.Connect(t.Context(), l.text(t, l.Reader)); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.reader.Close(context.Background()) })
	}
	if l.Latencies.URL != "" {
		l.seen = l.buckets(t)
	}
	legA(x)
}

// live is a site that is up, with its cluster, its host and its people.
type live struct {
	*Live
	m      *ProviderMap
	client *http.Client
	reader *pgx.Conn
	host   string
	seen   map[string]map[float64]float64 // the buckets of each latency when they were read last
}

// text reads a file that the map names.
func (l *live) text(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(l.m.At(name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

// token reads the token of a person at each call, since one of an issuer lives for minutes.
func (l *live) token(t *testing.T, who string) string {
	t.Helper()
	return l.text(t, l.Tokens[map[string]string{admin: "admin", operator: "operator", approver: "approver"}[who]])
}

func (l *live) ctl(t *testing.T, who string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), l.m.At(l.Ctl), args...)
	cmd.Env = append(os.Environ(), "AIOPS_HOME="+l.m.At(l.Home), "AIOPS_API_URL="+l.API, "AIOPS_API_TOKEN="+l.token(t, who))
	var out, said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &said
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("aiopsctl %s: %w: %s", strings.Join(args, " "), err, said.String())
	}
	return out.String(), nil
}

func (l *live) ask(t *testing.T, who, route, body string) (int, string) {
	t.Helper()
	method, path, _ := strings.Cut(route, " ")
	return l.call(t, l.client, method, strings.TrimSuffix(l.API, "/")+path, l.token(t, who), body)
}

func (l *live) call(t *testing.T, client *http.Client, method, url, token, body string) (int, string) {
	t.Helper()
	q, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		q.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		q.Header.Set("Content-Type", "application/json")
	}
	res, err := client.Do(q)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(b)
}

// step runs the command of a step, or tells the person that it is time.
func (l *live) step(t *testing.T, name string) (done bool) {
	t.Helper()
	args := l.Commands[name]
	if len(args) == 0 {
		fmt.Fprintf(os.Stderr, "\n>>> now by hand: %s\n", name)
		return false
	}
	cmd := exec.CommandContext(t.Context(), args[0], args[1:]...)
	cmd.Dir = l.m.dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", name, err, out)
	}
	return true
}

var agentLine = regexp.MustCompile(`(?m)^(\S+) .* (host +active|cluster)\b`)

// joins runs the two installers and finds the agents that are new after them, or takes those that the map
// names.
func (l *live) joins(t *testing.T) (string, string, time.Time) {
	t.Helper()
	found := func() map[string]string {
		list, err := l.ctl(t, operator, "agent", "list")
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, m := range agentLine.FindAllStringSubmatch(list, -1) {
			out[m[1]], _, _ = strings.Cut(m[2], " ")
		}
		return out
	}
	is, before, began := map[string]string{"host": l.Agents.Host, "cluster": l.Agents.Cluster}, found(), time.Now()
	for _, kind := range []string{"host", "cluster"} {
		if is[kind] != "" {
			began = time.Time{}
			continue
		}
		if !l.step(t, "join-"+kind) {
			began = time.Time{}
		}
		for end := time.Now().Add(l.within(2 * time.Minute)); is[kind] == ""; time.Sleep(time.Second) {
			for id, of := range found() {
				if before[id] == "" && of == kind {
					is[kind] = id
				}
			}
			if time.Now().After(end) {
				t.Fatalf("no new %s joined the fleet", kind)
			}
		}
	}
	l.host = is["host"]
	return is["host"], is["cluster"], began
}

func (l *live) sends(t *testing.T, id string) map[string]bool {
	t.Helper()
	now := time.Now()
	out, fill := map[string]bool{}, strings.NewReplacer("{{.Host}}", id, "{{.From}}", fmt.Sprint(now.Add(-time.Hour).UnixMilli()), "{{.To}}", fmt.Sprint(now.UnixMilli()))
	for name, look := range l.Signals {
		finds, err := regexp.Compile(fill.Replace(look.Finds))
		if err != nil {
			t.Fatal(err)
		}
		code, text := l.look(t, look, fill)
		out[name] = code == http.StatusOK && finds.MatchString(text)
	}
	return out
}

// look asks for what a look of the map says, with fill in its address.
func (l *live) look(t *testing.T, look Look, fill *strings.Replacer) (int, string) {
	t.Helper()
	client, token := l.client, ""
	if look.Token != "" {
		token = l.text(t, look.Token)
	}
	if look.CA != "" {
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM([]byte(l.text(t, look.CA))) {
			t.Fatalf("%s holds no certificate", look.CA)
		}
		client = &http.Client{Timeout: time.Minute, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, DisableKeepAlives: true}}
	}
	method := http.MethodGet
	if look.Body != "" {
		method = http.MethodPost
	}
	return l.call(t, client, method, fill.Replace(look.URL), token, fill.Replace(look.Body))
}

func (l *live) broken(what string) string {
	if what == host {
		return "host:agent/" + l.host
	}
	return l.Workload
}

func (l *live) deploys(t *testing.T)             { l.step(t, "deploy") }
func (l *live) breaks(t *testing.T, what string) { l.step(t, "break-"+what) }
func (l *live) heals(t *testing.T, what string)  { l.step(t, "heal-"+what) }
func (l *live) scans(t *testing.T)               { l.step(t, "scan") }

// What the far ends of the site got, a person sees.
func (l *live) told(*testing.T, string) ([]notice, bool)   { return nil, false }
func (l *live) marked(*testing.T, string) ([]string, bool) { return nil, false }
func (l *live) first(*testing.T, string) (string, bool)    { return "", false }
func (l *live) written(*testing.T) (int, int, bool)        { return 0, 0, false }
func (l *live) within(d time.Duration) time.Duration       { return max(d, l.Patience) }

// timed are the latencies that the kernel alone sees, by the series that has each (03-c3-kernel.md section 6).
// The incident itself has the time of its investigation.
var timed = map[string]string{
	"webhook ack":        "aiops_ingest_ack_seconds_bucket",
	"ack to incident":    "aiops_correlate_incident_seconds_bucket",
	"first notification": `aiops_notify_first_seconds_bucket{outcome!="held"}`,
}

// buckets are the counts of each of them by the upper bound of the bucket.
func (l *live) buckets(t *testing.T) map[string]map[float64]float64 {
	t.Helper()
	out := map[string]map[float64]float64{}
	for name, series := range timed {
		code, text := l.look(t, l.Latencies, strings.NewReplacer("{{.Query}}", url.QueryEscape("sum by (le) ("+series+")")))
		var is struct {
			Data struct {
				Result []struct {
					Metric struct{ Le string }
					Value  [2]any
				}
			}
		}
		if err := json.Unmarshal([]byte(text), &is); err != nil || code != http.StatusOK {
			t.Fatalf("the store answers the query of %s with %d: %v: %s", series, code, err, text)
		}
		out[name] = map[float64]float64{}
		for _, r := range is.Data.Result {
			le, err := strconv.ParseFloat(r.Metric.Le, 64)
			n, wrong := strconv.ParseFloat(fmt.Sprint(r.Value[1]), 64)
			if err := errors.Join(err, wrong); err != nil {
				t.Fatalf("%s: %v: %s", series, err, text)
			}
			out[name][le] = n
		}
	}
	return out
}

// measured is what the kernel measured since the last look: the quantile of each latency as the upper bound of its
// bucket, for the whole site. The kernel exports its series once in a while, so the look is repeated until the
// first notice is there, before which the two others came. What never comes is left to a person.
func (l *live) measured(t *testing.T, _ string) map[string][]time.Duration {
	t.Helper()
	if l.Latencies.URL == "" {
		return nil
	}
	out := map[string][]time.Duration{}
	for end := time.Now().Add(l.within(2 * time.Minute)); ; time.Sleep(time.Second) {
		now := l.buckets(t)
		clear(out)
		for _, e := range envelope {
			if d, ok := since(l.seen[e.name], now[e.name], e.quantile); ok {
				out[e.name] = []time.Duration{d}
			}
		}
		if len(out) == len(timed) || time.Now().After(end) {
			l.seen = now
			return out
		}
	}
}

// since is the quantile q of what the buckets now have more than before, or of all where a restart of the
// kernel began them again.
func since(before, now map[float64]float64, q float64) (time.Duration, bool) {
	all := math.Inf(1)
	if now[all] < before[all] {
		before = nil
	}
	n := now[all] - before[all]
	for _, le := range slices.Sorted(maps.Keys(now)) {
		if n > 0 && now[le]-before[le] >= q*n {
			// Over the last bound nothing says how long it took: far over every target.
			return time.Duration(min(le, time.Hour.Seconds()) * float64(time.Second)), true
		}
	}
	return 0, false
}

// TestALiveRunReadsTheLatencies: the three that no answer of the API has come out of the metrics store.
func TestALiveRunReadsTheLatencies(t *testing.T) {
	looks := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		looks++
		counts := map[string][3]int{"ingest_ack": {90, 100, 100}, "correlate": {0, 0, 0}, "notify_first": {}} // before the run: slower
		switch {
		case looks > 6: // the export that has all of it
			counts = map[string][3]int{"ingest_ack": {97, 107, 107}, "correlate": {1, 4, 4}, "notify_first": {0, 1, 2}}
		case looks > 3:
			counts["ingest_ack"] = [3]int{97, 107, 107}
		}
		for name, n := range counts {
			if q := r.FormValue("query"); r.Header.Get("Authorization") == "Bearer read" && strings.HasPrefix(q, "sum by (le) (aiops_"+name+"_") {
				if n[2] == 0 {
					fmt.Fprint(w, `{"data":{"result":[]}}`)
					return
				}
				fmt.Fprintf(w, `{"data":{"result":[{"metric":{"le":"0.25"},"value":[1,"%d"]},{"metric":{"le":"2"},"value":[1,"%d"]},{"metric":{"le":"+Inf"},"value":[1,"%d"]}]}}`, n[0], n[1], n[2])
				return
			}
		}
		http.Error(w, "no such series", http.StatusNotFound)
	}))
	defer srv.Close()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "token"), []byte("read\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	l := &live{m: &ProviderMap{dir: dir}, Live: &Live{Latencies: Look{URL: srv.URL + "/query?query={{.Query}}", Token: "token"}}, client: srv.Client()}
	l.seen = l.buckets(t)
	want := map[string][]time.Duration{"webhook ack": {250 * time.Millisecond}, "ack to incident": {2 * time.Second}, "first notification": {time.Hour}}
	if got := l.measured(t, ""); !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("the run measures %v, want %v", got, want)
	}
	if got := (&live{Live: &Live{}}).measured(t, ""); got != nil {
		t.Errorf("a map with no store measures %v", got)
	}
}

// TestALookWithABodyIsAPost: the store of the profiles answers no GET.
func TestALookWithABodyIsAPost(t *testing.T) {
	var asked string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		asked = r.Method + " " + r.Header.Get("Content-Type") + " " + string(b)
	}))
	defer srv.Close()
	l := &live{m: &ProviderMap{}, client: srv.Client(), Live: &Live{Signals: map[string]Look{"profiles": {URL: srv.URL, Body: `["{{.Host}}"]`}}}}
	if seen := l.sends(t, "acme.1"); asked != `POST application/json ["acme.1"]` || !seen["profiles"] {
		t.Errorf("the look asks %q, %v", asked, seen)
	}
}

func (l *live) shows(t *testing.T, query string) ([]string, bool) {
	t.Helper()
	if l.reader == nil {
		return nil, false
	}
	return shown(t, l.reader, query), true
}

// TestThePatternOfALiveMap: a maintainer copies a map that Read takes.
func TestThePatternOfALiveMap(t *testing.T) {
	m, err := Read(filepath.Join("providers", "live.example.yaml"))
	if err != nil || m.Live == nil {
		t.Fatalf("%+v, %v", m, err)
	}
	b, err := os.ReadFile(filepath.Join("providers", "live.example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for old, says := range map[string]string{"  api: https://aiops.example.com\n": "live.api is empty", "approver: ./approver.token": "no file of the approver", "    scan:": "scam is no step", "    traces:\n": "live.signals"} {
		text := strings.Replace(string(b), old, map[string]string{"    scan:": "    scam:", "    traces:\n": "    spans:\n"}[old], 1)
		file := filepath.Join(t.TempDir(), "map.yaml")
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(file); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("without %q: %v, want an error that says %q", old, err, says)
		}
	}
}
