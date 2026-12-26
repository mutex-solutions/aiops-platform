// SPDX-License-Identifier: Apache-2.0

package commandfindings_test

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	row "github.com/mutex-solutions/aiops-platform/plugins/command-findings"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/fake"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "rewrite the help goldens")

const secret = "aiops-in.acme.the-token-of-the-scanner"

// push is a payload as the site gets it.
type push struct {
	Schema, Cluster, Scanner, Scope, Format string
	Complete                                bool
	TakenAt                                 time.Time
	Items                                   []json.RawMessage
}

// world is a cluster with its API server, and a site with the ingest route.
type world struct {
	*testing.T
	api, site *httptest.Server
	account   string // the directory of the service account
	files     string

	mu      sync.Mutex
	objects map[string][]any // by the path of their list, which is there with a nil too
	page    int              // the size of a page, 0 for that of the request
	answer  func(path string, n int) int
	asked   map[string]int // how often a path was asked for
	version int            // of the store
	moves   bool           // the version changes with each page
	busy    []int          // the answers of the site before it takes anything
	refuses map[string]int // the answer to a scope
	got     []push
	times   []time.Time // of the requests to the site
}

func newWorld(t *testing.T) *world {
	w := &world{T: t, account: t.TempDir(), files: t.TempDir(), objects: map[string][]any{}, asked: map[string]int{}, refuses: map[string]int{}, version: 7}
	w.api, w.site = httptest.NewTLSServer(http.HandlerFunc(w.serveAPI)), httptest.NewServer(http.HandlerFunc(w.serveSite))
	t.Cleanup(w.api.Close)
	t.Cleanup(w.site.Close)
	w.write(w.account+"/token", "the-account\n")
	w.write(w.account+"/ca.crt", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: w.api.Certificate().Raw})))
	w.write(w.files+"/token", secret+"\n")
	return w
}

func (w *world) write(name, text string) {
	w.Helper()
	if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
		w.Fatal(err)
	}
}

func (w *world) serveAPI(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	defer w.mu.Unlock()
	path := r.URL.Path
	w.asked[path]++
	all, there := w.objects[path]
	code := http.StatusOK
	if w.answer != nil {
		code = w.answer(path, w.asked[path])
	}
	switch {
	case r.Header.Get("Authorization") != "Bearer the-account" || r.Method != http.MethodGet:
		code = http.StatusUnauthorized
	case code == http.StatusOK && !there:
		code = http.StatusNotFound
	}
	if code != http.StatusOK {
		rw.WriteHeader(code)
		return
	}
	var from, limit int
	_, _ = fmt.Sscan(r.URL.Query().Get("continue"), &from)
	_, _ = fmt.Sscan(r.URL.Query().Get("limit"), &limit)
	if w.page > 0 {
		limit = w.page
	}
	to, next := min(from+limit, len(all)), ""
	if to < len(all) {
		next = fmt.Sprint(to)
	}
	if w.moves {
		w.version++
	}
	e := json.NewEncoder(rw)
	e.SetEscapeHTML(false)
	_ = e.Encode(map[string]any{"metadata": map[string]string{"resourceVersion": fmt.Sprint(w.version), "continue": next}, "items": append([]any{}, all[from:to]...)})
}

func (w *world) serveSite(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.times = append(w.times, time.Now())
	if len(w.busy) > 0 {
		code := w.busy[0]
		w.busy = w.busy[1:]
		if code == http.StatusTooManyRequests {
			rw.Header().Set("Retry-After", "1")
		}
		if code == http.StatusFound {
			rw.Header().Set("Location", "/elsewhere")
		}
		http.Error(rw, "not now", code)
		return
	}
	b, _ := io.ReadAll(http.MaxBytesReader(rw, r.Body, signals.MaxBody))
	var p push
	if r.URL.Path != "/v1/ingest/policyreport" || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+secret || json.Unmarshal(b, &p) != nil {
		rw.WriteHeader(http.StatusUnauthorized)
		return
	}
	if code := w.refuses[p.Scope]; code != 0 {
		http.Error(rw, "refused", code)
		return
	}
	w.got = append(w.got, p)
	_, _ = io.WriteString(rw, `{"id": "g"}`)
}

const (
	namespaces = "/api/v1/namespaces"
	ofCluster  = "/apis/openreports.io/v1alpha1/clusterreports"
)

func ofNamespace(name string) string {
	return "/apis/openreports.io/v1alpha1/namespaces/" + name + "/reports"
}

// has gives the cluster namespaces with reports.
func (w *world) has(of map[string][]any) {
	w.objects = map[string][]any{namespaces: nil, ofCluster: of[""]}
	for _, name := range slices.Sorted(maps.Keys(of)) {
		if name != "" {
			w.objects[namespaces] = append(w.objects[namespaces], map[string]any{"metadata": map[string]string{"name": name}})
			w.objects[ofNamespace(name)] = of[name]
		}
	}
}

type fields = map[string]any

// report is one of a resource, with a result of each rule.
func report(kind, name string, more fields, rules ...string) fields {
	var results []any
	for _, r := range rules {
		results = append(results, fields{"policy": r, "rule": r, "result": "fail", "severity": "high", "message": "a < b"})
	}
	out := fields{"apiVersion": "openreports.io/v1alpha1", "kind": "Report", "source": "kyverno", "scope": fields{"kind": kind, "name": name}, "results": results, "summary": fields{"fail": len(rules)},
		"metadata": fields{"name": name, "annotations": fields{"a": "of-the-customer"}, "labels": fields{"app.kubernetes.io/managed-by": "kyverno"}, "managedFields": []any{fields{"manager": "of-the-customer"}}}}
	maps.Copy(out, more)
	return out
}

func mountRow(t *testing.T, site *httptest.Server, cfg map[string]any) (*kernel.Root, *kernel.Fiber) {
	root := kerneltest.New(t)
	dials, p := dialerfake.New()
	if site != nil {
		dials.Route("example.com:443", strings.TrimPrefix(site.URL, "https://"))
	}
	kerneltest.Mount(root, p)
	return root, root.Plugin(row.Plugin, cfg)
}

// MountCommands mounts the row on a root of its own for the obligations of commands,
// as step 5 of plugin check does.
func MountCommands(t *testing.T) (conformance.Subject, *kernel.Root) {
	w := newWorld(t)
	w.has(map[string][]any{"shop": {report("Deployment", "web", nil, "p")}, "idle": nil})
	site := httptest.NewTLSServer(http.HandlerFunc(w.serveSite))
	t.Cleanup(site.Close)
	w.write(w.files+"/ca.pem", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: site.Certificate().Raw})))
	root, f := mountRow(t, site, map[string]any{"apiUrl": w.api.URL, "account": w.account, "caFile": w.files + "/ca.pem", "tokenFile": w.files + "/token"})
	return conformance.Contribution(f, "fixtures"), root
}

// The row keeps the obligations of a command on the cases of its fixtures (ADR-061
// decision 5).
func TestObligations(t *testing.T) { conformance.Run(t, MountCommands) }

// The help of the command is the CLI spec (ADR-061 decision 30).
func TestHelp(t *testing.T) { conformance.Help(t, MountCommands, *update) }

// push runs the command on the world, for openreports unless argv says else.
func (w *world) push(stdin string, argv ...string) (code int, out, errOut string) {
	w.Helper()
	root, _ := mountRow(w.T, nil, map[string]any{"apiUrl": w.api.URL, "account": w.account})
	rec, p := fake.New()
	rec.Dir = w.files
	kerneltest.Mount(root, p)
	if err := root.Settle(w.Context()); err != nil {
		w.Fatal(err)
	}
	var o, e bytes.Buffer
	code, _ = rec.Dispatch(w.Context(), append([]string{"findings", "push", "--url", w.site.URL + "/v1/ingest/policyreport", "--cluster", "prod", "--scanner", "kyverno", "--format", "openreports", "--token-file", "token"}, argv...),
		commands.Streams{In: strings.NewReader(stdin), Out: &o, Err: &e})
	if strings.Contains(o.String()+e.String(), secret) || strings.Contains(o.String()+e.String(), "the-account") {
		w.Errorf("the command prints a token: %s%s", o.String(), e.String())
	}
	return code, o.String(), e.String()
}

// sent is what the site got, "<scope>" with a star where it is complete, and how many items.
func (w *world) sent() (out []string) {
	for _, p := range w.got {
		star := ""
		if p.Complete {
			star = "*"
		}
		out = append(out, fmt.Sprintf("%s%s %d", p.Scope, star, len(p.Items)))
	}
	return out
}

// index is the last payload, which has to be the index, by its names.
func (w *world) index() (names []string) {
	w.Helper()
	if len(w.got) == 0 || w.got[len(w.got)-1].Scope != signals.IndexScope {
		w.Fatalf("the last payload is not the index: %q", w.sent())
	}
	for _, i := range w.got[len(w.got)-1].Items {
		var name string
		if err := json.Unmarshal(i, &name); err != nil {
			w.Fatal(err)
		}
		names = append(names, name)
	}
	return names
}

// TestEachScopeIsSentAndThenTheIndex: every page of a listing comes from one version of the store, a
// scope with nothing in it is sent too, since that is what closes its findings, and an object leaves
// behind what no finding needs (ADR-018 decisions 3 to 5).
func TestEachScopeIsSentAndThenTheIndex(t *testing.T) {
	w := newWorld(t)
	var many []any
	for i := range 7 {
		many = append(many, report("Deployment", fmt.Sprint("web-", i), nil, "p"))
	}
	w.has(map[string][]any{"": {report("Namespace", "shop", nil, "q")}, "shop": many, "idle": nil})
	w.page = 3
	began := time.Now()
	code, out, errOut := w.push("")
	if code != 0 || out != "prod: 3 scopes of kyverno are sent, and the index is complete\n" || errOut != "" {
		t.Fatalf("exit %d, %q, %q", code, out, errOut)
	}
	if got, want := w.sent(), []string{"_cluster* 1", "idle* 0", "shop* 7", "_index* 3"}; !slices.Equal(got, want) {
		t.Errorf("the site got %q, want %q", got, want)
	}
	if got := w.index(); !slices.Equal(got, []string{"_cluster", "idle", "shop"}) {
		t.Errorf("the index names %q", got)
	}
	for _, p := range w.got {
		if p.Schema != "findings/1" || p.Cluster != "prod" || p.Scanner != "kyverno" || p.Format != "openreports" || p.TakenAt.Before(began.Add(-time.Second)) || p.TakenAt.After(time.Now()) {
			t.Errorf("the head of a payload is %+v", p)
		}
	}
	item := string(w.got[2].Items[0])
	for _, gone := range []string{"of-the-customer", "managedFields", "labels", "summary", `\u003c`} {
		if strings.Contains(item, gone) {
			t.Errorf("an item has %s: %s", gone, item)
		}
	}
	if !strings.Contains(item, `"scope":{"kind":"Deployment","name":"web-0"}`) || !strings.Contains(item, "a < b") {
		t.Errorf("an item lost what a finding needs: %s", item)
	}
	if n := w.asked[ofNamespace("shop")]; n != 3 {
		t.Errorf("7 objects came in %d pages of 3", n)
	}
}

// TestAListingThatFailsClosesNothing: a version that is gone starts the listing again, a server that is
// busy is asked again, and one that stays away leaves the scope incomplete, with the index.
func TestAListingThatFailsClosesNothing(t *testing.T) {
	for name, c := range map[string]struct {
		answer func(path string, n int) int
		moves  bool
		sent   []string
		says   string // "" for a push that is whole
	}{
		"a version that is gone":   {func(p string, n int) int { return map[bool]int{true: 410}[p == ofNamespace("shop") && n == 2] }, false, []string{"_cluster* 0", "idle* 0", "shop* 3", "_index* 3"}, ""},
		"a server that is busy":    {func(p string, n int) int { return map[bool]int{true: 429}[p == ofNamespace("shop") && n == 2] }, false, []string{"_cluster* 0", "idle* 0", "shop* 3", "_index* 3"}, ""},
		"a page that fails":        {func(p string, n int) int { return map[bool]int{true: 500}[p == ofNamespace("shop") && n >= 2] }, false, []string{"_cluster* 0", "idle* 0", "shop 2", "_index 3"}, "the listing of shop"},
		"a listing that fails":     {func(p string, n int) int { return map[bool]int{true: 500}[p == ofNamespace("shop")] }, false, []string{"_cluster* 0", "idle* 0", "_index 2"}, "the listing of shop"},
		"pages of other versions":  {func(string, int) int { return 0 }, true, []string{"_cluster* 0", "idle* 0", "shop 2", "_index 3"}, "the listing of shop"},
		"no namespaces":            {func(p string, n int) int { return map[bool]int{true: 403}[p == namespaces] }, false, nil, "403"},
		"no permission":            {func(p string, n int) int { return map[bool]int{true: 403}[p == ofCluster] }, false, nil, "403"},
		"no such kind of a report": {func(p string, n int) int { return map[bool]int{true: 404}[p == ofCluster] }, false, nil, "is the scanner there"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.has(map[string][]any{"shop": {report("Pod", "a", nil, "p"), report("Pod", "b", nil, "p"), report("Pod", "c", nil, "p")}, "idle": nil})
			w.page, w.moves = 2, c.moves
			w.answer = func(p string, n int) int {
				return max(c.answer(p, n), 0) + map[bool]int{true: 200}[c.answer(p, n) == 0]
			}
			code, _, errOut := w.push("")
			if (code == 0) != (c.says == "") || !strings.Contains(errOut, c.says) || !slices.Equal(w.sent(), c.sent) {
				t.Errorf("exit %d, %q, sent %q; want %q and %q", code, errOut, w.sent(), c.sent, c.says)
			}
		})
	}
}

// TestAScopeThatDoesNotFitIsSplit: a namespace above the limit of a payload is one scope for each kind
// of resource, and a kind above it is sent in pieces that say they are incomplete, which ends the
// job as failed. No result is lost or sent twice (ADR-018 decision 3).
func TestAScopeThatDoesNotFitIsSplit(t *testing.T) {
	long := strings.Repeat("x", 1000)
	w := newWorld(t)
	rules := func(kind string, n int) (out []string) {
		for i := range n {
			out = append(out, fmt.Sprint(kind, "-", i, "-", long))
		}
		return out
	}
	// A report on resources of two kinds, as the retired group has them.
	mixed := report("", "mixed", fields{"scope": nil, "results": []any{fields{"policy": "mixed", "result": "fail", "resources": []any{fields{"kind": "Job", "name": "j"}, fields{"kind": "Pod", "name": "p"}}}}})
	w.has(map[string][]any{
		"wide": {report("Pod", "a", nil, rules("pod", 300)...), report("Service", "b", nil, rules("service", 300)...), mixed},
		"deep": {report("Pod", "a", nil, rules("deep", 1200)...)},
		"over": {report("Pod", "a", fields{"results": []any{fields{"policy": "one", "result": "fail", "message": strings.Repeat("y", signals.MaxBody)}}})},
	})
	code, _, errOut := w.push("")
	if code != 1 || !strings.Contains(errOut, "deep holds more of one kind") || strings.Contains(errOut, "wide") || !strings.Contains(errOut, "1 results of over are larger") {
		t.Errorf("exit %d, %q", code, errOut)
	}
	if got, want := w.index(), []string{"_cluster", "deep/Pod", "over/Pod", "wide/Job", "wide/Pod", "wide/Service"}; !slices.Equal(got, want) {
		t.Errorf("the index names %q, want %q", got, want)
	}
	seen, pieces := map[string]int{}, 0
	for _, p := range w.got {
		if n := len(p.Items); p.Complete != !(p.Scope == "deep/Pod" || p.Scope == "over/Pod") {
			t.Errorf("%s with %d items says complete %v", p.Scope, n, p.Complete)
		}
		if p.Scope == "deep/Pod" {
			pieces++
		}
		for _, i := range p.Items {
			var r struct {
				Results []struct {
					Policy              string
					Resources, Subjects []struct{ Kind string }
				}
			}
			if p.Scope == signals.IndexScope {
				continue
			}
			if err := json.Unmarshal(i, &r); err != nil {
				t.Fatal(err)
			}
			for _, x := range r.Results {
				rule, _, _ := strings.Cut(x.Policy, "-x")
				for _, on := range x.Resources {
					rule += " on " + on.Kind
				}
				seen[rule]++
			}
		}
	}
	if seen["mixed on Job"] != 1 || seen["mixed on Pod"] != 1 || len(seen) != 300+300+1200+2 || slices.Max(slices.Collect(maps.Values(seen))) != 1 || pieces < 2 {
		t.Errorf("%d results in %d pieces of deep; mixed is there %d and %d times", len(seen), pieces, seen["mixed on Job"], seen["mixed on Pod"])
	}
}

// TestAResultOfAnotherScannerIsLeftOut: more than one writes reports of the same kinds, and a push is
// of one. A result on no resource is no finding, and the site would refuse the payload that has one.
func TestAResultOfAnotherScannerIsLeftOut(t *testing.T) {
	w := newWorld(t)
	of := func(source, by string, policy string) fields {
		return report("Pod", policy, fields{"source": source, "metadata": fields{"name": policy, "labels": fields{"app.kubernetes.io/managed-by": by}}}, policy)
	}
	w.has(map[string][]any{"shop": {of("kyverno", "", "own"), of("KyvernoValidatingPolicy", "", "own-too"), of("ValidatingAdmissionPolicy", "kyverno", "by-its-label"), of("", "", "of-nobody"),
		of("another", "", "foreign"), of("", "another", "foreign-by-label"), report("", "nameless", fields{"scope": nil}, "nameless")}})
	code, _, errOut := w.push("")
	if code != 0 || !strings.Contains(errOut, "2 results are of another scanner than kyverno") || !strings.Contains(errOut, "1 results are on no resource") {
		t.Errorf("exit %d, %q", code, errOut)
	}
	text := fmt.Sprintf("%s", w.got[1].Items)
	if len(w.got[1].Items) != 4 || strings.Contains(text, "foreign") || strings.Contains(text, "nameless") {
		t.Errorf("the site got %s", text)
	}
}

// TestAnErrorOfTheScannerClosesNothing: a scope with a result that is an error is not complete, since
// nobody knows what the scanner missed there, and the others are (ADR-018 decision 4).
func TestAnErrorOfTheScannerClosesNothing(t *testing.T) {
	w := newWorld(t)
	w.has(map[string][]any{"idle": nil, "shop": {report("Pod", "a", fields{"results": []any{fields{"policy": "p", "result": "error"}, fields{"policy": "q", "result": "fail"}}})}})
	code, _, errOut := w.push("")
	if code != 0 || !strings.Contains(errOut, "1 results of shop are errors") || !slices.Equal(w.sent(), []string{"_cluster* 0", "idle* 0", "shop 1", "_index* 3"}) {
		t.Errorf("exit %d, %q, sent %q", code, errOut, w.sent())
	}
}

// TestABusySiteIsAskedAgain: as its Retry-After says, within the time of the push. Without one the
// pause grows, and a site that refuses the token or the address is asked once.
func TestABusySiteIsAskedAgain(t *testing.T) {
	for name, c := range map[string]struct {
		busy    []int
		timeout string
		code    int
		says    string
		calls   int
		least   time.Duration // before the second request
	}{
		"busy":               {[]int{429}, "1m", 0, "", 4, time.Second},
		"away":               {[]int{502}, "1m", 0, "", 4, time.Second},
		"busy for too long":  {[]int{429, 429, 429, 429}, "1500ms", 1, "the time of the push is over: the site is busy: 429", 2, time.Second},
		"a token that ended": {[]int{401}, "1m", 1, "does not take the token", 1, 0},
		"no such route":      {[]int{404}, "1m", 1, "at the address of the ingest route", 1, 0},
		"a redirect":         {[]int{302}, "1m", 1, "302 Found", 1, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.has(map[string][]any{"shop": {report("Pod", "a", nil, "p")}})
			w.busy = c.busy
			code, _, errOut := w.push("", "--timeout", c.timeout)
			if code != c.code || !strings.Contains(errOut, c.says) || len(w.times) != c.calls {
				t.Fatalf("exit %d, %q after %d requests; want %d, %q after %d", code, errOut, len(w.times), c.code, c.says, c.calls)
			}
			if c.calls > 1 && w.times[1].Sub(w.times[0]) < c.least {
				t.Errorf("the second request came after %s", w.times[1].Sub(w.times[0]))
			}
		})
	}
}

// TestTheIndexIsCompleteOnlyWithEachScope: one scope that the site refuses does not hold up the others,
// and the index then closes nothing (ADR-018 decision 5).
func TestTheIndexIsCompleteOnlyWithEachScope(t *testing.T) {
	w := newWorld(t)
	w.has(map[string][]any{"a": nil, "b": nil, "c": nil})
	w.refuses["b"] = http.StatusBadRequest
	code, _, errOut := w.push("")
	if code != 1 || !strings.Contains(errOut, "b does not arrive: 400") || !slices.Equal(w.sent(), []string{"_cluster* 0", "a* 0", "c* 0", "_index 4"}) {
		t.Errorf("exit %d, %q, sent %q", code, errOut, w.sent())
	}
}

// scan is a file of Kubescape in the form that v4.0.20 writes, cut to what matters here.
func scan(metadata, coverage string, results ...string) string {
	return `{"generationTime": "2026-01-02T03:04:05Z", "clusterName": "x", "summaryDetails": {"controls": {}}, "metadata": ` + metadata + coverage + `, "results": [` + strings.Join(results, ",") + `], "resources": [{"object": {"data": "of-the-customer"}}]}`
}

func onResource(id string, statuses ...string) string {
	var controls []string
	for i, s := range statuses {
		controls = append(controls, fmt.Sprintf(`{"controlID": "C-%d", "name": "n", "severity": "High", "status": {"status": %q, "subStatus": ""}, "rules": [{"name": "r", "paths": [{"failedPath": "of-the-customer"}]}]}`, i, s))
	}
	return fmt.Sprintf(`{"resourceID": %q, "controls": [%s], "prioritizedResource": {}}`, id, strings.Join(controls, ","))
}

// TestAScanIsSentByNamespace: the scope is the namespace of the resource and the time that of the scan.
// What the scanner did not look at makes incomplete what it names, or everything (ADR-018 decision 4).
func TestAScanIsSentByNamespace(t *testing.T) {
	results := []string{onResource("apps/v1/shop/Deployment/web", "failed", "passed"), onResource("/v1/pay/Pod/p", "skipped"), onResource("/v1//Node/n", "failed")}
	const cluster = `{"targetMetadata": {"clusterContextMetadata": {"namespaceToNumberOfResources": {"shop": 2, "idle": 0}}}, "scanMetadata": %s}`
	for name, c := range map[string]struct {
		scan, coverage string
		results        []string
		sent           []string
		index          []string
		says           string
	}{
		"the whole cluster": {`{}`, "", results, []string{"_cluster* 1", "idle* 0", "pay* 1", "shop* 1", "_index* 4"}, []string{"_cluster", "idle", "pay", "shop"}, ""},
		"namespaces that it left out": {`{"excludedNamespaces": ["kube-system,dev", "test"]}`, "", results, []string{"_cluster* 1", "idle* 0", "pay* 1", "shop* 1", "_index* 7"},
			[]string{"kube-system", "dev", "test", "_cluster", "idle", "pay", "shop"}, ""},
		"some namespaces alone":            {`{"includeNamespaces": ["shop"]}`, "", results, []string{"_cluster* 1", "idle* 0", "pay* 1", "shop* 1", "_index 4"}, nil, ""},
		"a control that was not evaluated": {`{}`, `, "scanCoverage": {"notEvaluatedControls": [{"controlID": "C-9", "reason": "timeout"}]}`, results, []string{"_cluster 1", "idle 0", "pay 1", "shop 1", "_index* 4"}, nil, "the control C-9"},
		"a kind that was not listed":       {`{}`, `, "scanCoverage": {"failedGVRPulls": [{"gvr": "apps/v1/deployments"}]}`, results, []string{"_cluster 1", "idle 0", "pay 1", "shop 1", "_index 4"}, nil, "apps/v1/deployments"},
		"a list that failed in one": {`{}`, `, "scanCoverage": {"partialGVRPulls": [{"gvr": "/v1/pods", "selector": "metadata.namespace=pay", "error": "x"}]}`, results,
			[]string{"_cluster* 1", "idle* 0", "pay 1", "shop* 1", "_index 4"}, nil, "metadata.namespace=pay"},
		"a result that is none": {`{}`, "", append(results, onResource("/v1/pay/Pod/q", "passed", "")), []string{"_cluster* 1", "idle* 0", "pay 2", "shop* 1", "_index* 4"}, nil, "1 controls on /v1/pay/Pod/q"},
	} {
		w := newWorld(t)
		w.write(w.files+"/scan.json", scan(fmt.Sprintf(cluster, c.scan), c.coverage, c.results...))
		code, _, errOut := w.push("", "--scanner", "kubescape", "--format", "kubescape", "--file", "scan.json")
		if code != 0 || !slices.Equal(w.sent(), c.sent) || c.index != nil && !slices.Equal(w.index(), c.index) || !strings.Contains(errOut, c.says) || c.says == "" && errOut != "" {
			t.Errorf("%s: exit %d, %q, sent %q with the index %q; want %q and %q", name, code, errOut, w.sent(), w.index(), c.sent, c.says)
		}
		for _, p := range w.got {
			if !p.TakenAt.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) || strings.Contains(fmt.Sprintf("%s", p.Items), "of-the-customer") {
				t.Errorf("%s: a payload is %+v", name, p)
			}
		}
		if len(w.asked) != 0 {
			t.Errorf("%s: a push of a file asks the cluster for %v", name, w.asked)
		}
	}
	for name, c := range map[string]struct{ text, says string }{
		"files and no cluster": {scan(`{"scanMetadata": {"scanningTarget": 4}}`, ""), "of files and of no cluster"},
		"no JSON":              {"Controls: 3", "no scan of kubescape"},
		"another JSON":         {`{"a": 1}`, "no scan of kubescape"},
	} {
		w := newWorld(t)
		if code, _, errOut := w.push(c.text, "--format", "kubescape", "--file", "-"); code != 1 || !strings.Contains(errOut, c.says) || len(w.got) != 0 {
			t.Errorf("%s: exit %d, %q, sent %q", name, code, errOut, w.sent())
		}
	}
}

func TestACommandLineThatSaysTooLittle(t *testing.T) {
	w := newWorld(t)
	for name, c := range map[string]struct {
		argv []string
		code int
		says string
	}{
		"in clear to another host": {[]string{"--url", "http://aiops.example.com/v1/ingest/policyreport"}, 2, "in clear"},
		"with a query":             {[]string{"--url", "https://aiops.example.com/v1?token=x"}, 2, "no address of an ingest route"},
		"another format":           {[]string{"--format", "sarif"}, 2, "none of wgpolicy"},
		"a file of reports":        {[]string{"--file", "x.json"}, 2, "read from the cluster"},
		"a scan with no file":      {[]string{"--format", "kubescape"}, 2, "needs --file"},
		"no time":                  {[]string{"--timeout", "0"}, 2, "is no duration"},
		"no cluster":               {[]string{"--cluster", ""}, 2, "name the cluster"},
		"no token":                 {[]string{"--token-file", ""}, 1, "no signal-ingest token"},
		"a token that is absent":   {[]string{"--token-file", "absent"}, 1, "no such file"},
	} {
		if code, _, errOut := w.push("", c.argv...); code != c.code || !strings.Contains(errOut, c.says) || len(w.times) != 0 {
			t.Errorf("%s: exit %d, %q; want %d, %q", name, code, errOut, c.code, c.says)
		}
	}
	for name, cfg := range map[string]map[string]any{"an address in clear": {"apiUrl": "http://api"}, "a relative account": {"account": "account"}, "a relative authority": {"caFile": "ca.pem"}, "a relative token": {"tokenFile": "token"}} {
		if _, err := row.Plugin.Decode(cfg); err == nil {
			t.Errorf("the row takes the config with %s", name)
		}
	}
}
