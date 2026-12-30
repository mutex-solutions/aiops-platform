// SPDX-License-Identifier: Apache-2.0

package adminapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	managerfake "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/fake"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// spec names the artifact that the manager of these cases can install.
const spec = "oci://registry.test/hours:0.1.0"

// newManaged is a site with a manager, a row, an artifact and what a purge would drop.
func newManaged(t *testing.T) (*site, *managerfake.Fake) {
	t.Helper()
	s := newSite(t, nil)
	f, p := managerfake.New()
	f.Put(plugininventory.Row{ID: "echo", Plugin: "acme/echo", State: kernel.Active})
	f.Put(plugininventory.Row{ID: "plugin-manager", Plugin: "aiops/plugin-manager", State: kernel.Active})
	f.SetSite(pluginmanager.Site{Site: operations.Site{Added: []operations.Added{{ID: "acme/echo"}}}})
	f.SetSettings(operations.RowSettings{Row: "echo", Plugin: "acme/echo", Added: "acme/echo", Digest: actID,
		Schema: []byte(`{"type":"object","properties":{"url":{"type":"string"}}}`), Fields: []operations.SettingField{{Name: "url"}}})
	f.SetWants("acme/hours", []operations.Want{{Scope: "acme/hours", Name: "key", Rows: []string{"quiet"}, To: []string{"https://registry.test"}, Digest: actID}})
	f.Offer(spec, operations.Inspected{ID: "acme/hours", Version: "0.1.0", Digest: "sha256:0a", Rows: []operations.Row{{ID: "quiet", Plugin: "acme/hours"}}},
		operations.Found{Index: "project", ID: "acme/hours", Version: "0.1.0", Spec: spec})
	f.OfferReview(spec, pluginmanager.Review{ID: "acme/hours", Version: "0.1.0", Digest: "sha256:0a"})
	f.Store("acme/ledger", wire.Namespace{Kind: "kv", Name: "acme/ledger"})
	kerneltest.Mount(s.root, p)
	s.bind(root, tenants.PlatformAdmin)
	s.bind(ann, tenants.TenantAdmin)
	return s, f
}

// lines makes the request and reads each line of the answer.
func (s *site) lines(as, route, body string) (int, []pluginmanager.Answer) {
	s.Helper()
	code, text := s.asks(as, route, body)
	var out []pluginmanager.Answer
	for d := json.NewDecoder(strings.NewReader(text)); d.More(); {
		var a pluginmanager.Answer
		if err := d.Decode(&a); err != nil {
			s.Fatalf("%s answers %q: %v", route, text, err)
		}
		out = append(out, a)
	}
	return code, out
}

const plugins = "/v1/admin/plugins"

const actID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// Even a route that lets everyone through cannot give either administrator the other's rights.
func TestTheProvidersCheckTheCallerAgain(t *testing.T) {
	s, f := newManaged(t)
	s.http.Permit(func(context.Context, tenants.Permission) bool { return true })
	s.wants(ann, "PUT /v1/admin/platform-users", `{"subject":"fake#ann","role":"platform-admin"}`, 403, "forbidden\n")
	s.wants(root, "PUT /v1/admin/bindings/fake%23root/tenant-admin", "", 403, "forbidden\n")
	s.wants(root, "PUT /v1/admin/secrets/"+part(scope)+"/k", "v", 403, "forbidden\n")
	for route, as := range map[string]string{"/settings?row=echo": ann, "/wants?id=acme%2Fhours": root} {
		if code, a := s.lines(as, "GET "+plugins+route, ""); code != 403 || len(a) != 1 || !a[0].Error.Has(wire.CausePeer) {
			t.Errorf("%s = %d %+v; want 403 with peer", route, code, a)
		}
	}
	for route, body := range map[string]string{"/search": `{}`, "/disable": `{"row":"echo"}`} {
		if code, _ := s.lines(ann, "POST "+plugins+route, body); code != 403 || len(f.Records()) != 0 {
			t.Errorf("%s = %d with %d records, want 403 and none", route, code, len(f.Records()))
		}
	}
}

// Each plugin route needs platform.plugins except Wants, which needs secrets.write. Only mutations
// leave an audit row naming the caller.
func TestEachPluginRouteAsksTheManager(t *testing.T) {
	const ask = `{"id":"` + actID + `","do":"` + pluginmanager.Enable + `","rows":["missing"]}`
	const configure = `{"id":"` + actID + `","do":"` + pluginmanager.Configure + `","settings":[{"row":"echo","digest":"` + actID + `","set":{"url":"https://registry.test"}}],"on":true}`
	for _, c := range []struct {
		route, body string
		holds       string // of the answer
		record      string // "<action> <object> <outcome>" for a synchronous mutation
		usesAct     bool   // the request starts or reads an act that writes its audit row asynchronously
	}{
		{"GET " + plugins, "", `{"plugins":[{"id":"echo","plugin":"acme/echo","version":"","runtime":"","origin":"","signer":"","scope":"","state":"ACTIVE",`, "", false},
		{"GET " + plugins + "/site", "", `{"site":{"added":[{"id":"acme/echo",`, "", false},
		{"GET " + plugins + "/settings?row=echo", "", `{"settings":{"row":"echo","plugin":"acme/echo","added":"acme/echo","enabled":false,` +
			`"fields":[{"name":"url","set":false,"hidden":false,"by":{"layer":"","file":""}}],"digest":"` + actID +
			`","twoPeople":false,"schema":{"type":"object","properties":{"url":{"type":"string"}}}}}`, "", false},
		{"GET " + plugins + "/wants?id=acme%2Fhours", "", `{"wants":[{"scope":"acme/hours","name":"key","rows":["quiet"],"to":["https://registry.test"],"digest":"` + actID + `"}]}`, "", false},
		{"GET " + plugins + "/wants?id=acme%2Fecho", "", `{"wants":[]}`, "", false},
		{"POST " + plugins + "/inspect", `{"spec": "` + spec + `"}`, `{"digest":"sha256:0a","id":"acme/hours","version":"0.1.0",`, "", false},
		{"POST " + plugins + "/review", `{"spec": "` + spec + `"}`, `{"id":"acme/hours","version":"0.1.0","digest":"sha256:0a",`, "", false},
		{"POST " + plugins + "/acts", ask, `{"id":"` + actID + `","do":"plugin.enable",`, "", true},
		{"POST " + plugins + "/acts", configure, `"fields":["echo.url"],"on":true`, "", true},
		{"GET " + plugins + "/acts", "", `{"acts":[{"id":"` + actID + `",`, "", true},
		{"GET " + plugins + "/acts/" + actID, "", `{"id":"` + actID + `","do":"plugin.enable",`, "", true},
		{"POST " + plugins + "/search", `{"query": "hours"}`, `{"found":[{"index":"project","id":"acme/hours",`, "", false},
		{"POST " + plugins + "/install", `{"spec": "` + spec + `"}`, `"artifact":{"id":"acme/hours","digest":"sha256:0a"}`, "plugin.install acme/hours passed", false},
		{"POST " + plugins + "/install", `{"digest": "sha256:0a"}`, `"artifact":{"id":"acme/hours","digest":"sha256:0a"}`, "plugin.install acme/hours passed", false},
		{"POST " + plugins + "/enable", `{"row": "echo"}`, `{"result":{"id":1,"source":"aiopsctl plugin enable","status":"passed"`, "plugin.enable echo passed", false},
		{"POST " + plugins + "/disable", `{"row": "echo"}`, `{"result":{"id":1,"source":"aiopsctl plugin disable","status":"passed"`, "plugin.disable echo passed", false},
		{"POST " + plugins + "/purge", `{"id": "acme/ledger", "externalCleared": ["mail"]}`, `{"purged":{"scope":"acme/ledger","namespaces":[{"kind":"kv","name":"acme/ledger"}]}}`, "plugin.purge acme/ledger purged", false},
		{"GET " + plugins + "/drained", "", `{"drained":[]}`, "", false},
	} {
		t.Run(strings.ReplaceAll(c.route, "/", "|"), func(t *testing.T) {
			s, f := newManaged(t)
			f.Approve("acme/ledger")
			allowed, denied := root, ann
			if strings.HasPrefix(c.route, "GET "+plugins+"/wants?") {
				allowed, denied = ann, root
			}
			s.wants("", c.route, c.body, 401, "unauthorized\n")
			s.wants(denied, c.route, c.body, 403, "forbidden\n")
			if n := len(f.Records()); n != 0 {
				t.Errorf("the refused requests left %+v", f.Records())
			}
			if c.usesAct && strings.HasPrefix(c.route, "GET ") {
				if code, text := s.asks(root, "POST "+plugins+"/acts", ask); code != 200 {
					t.Fatalf("starting the act to read = %d %q", code, text)
				}
			}
			if code, text := s.asks(allowed, c.route, c.body); code != 200 || !strings.Contains(text, c.holds) {
				t.Errorf("%s = %d %q; want %q", c.route, code, text, c.holds)
			}
			if c.usesAct {
				return // the act may still be running
			}
			var got string
			for _, r := range f.Records() {
				got += r.Action + " " + r.Object + " " + r.Detail["outcome"]
				if r.Actor != "fake#root" {
					t.Errorf("the row %+v", r)
				}
			}
			if got != c.record {
				t.Errorf("the chain holds %q, want %q", got, c.record)
			}
		})
	}
	s, _ := newManaged(t)
	s.asks(root, "POST "+plugins+"/install", `{"spec": "`+spec+`"}`)
	if code, as := s.lines(root, "POST "+plugins+"/remove", `{"id": "acme/hours"}`); code != 200 || len(as) != 1 || as[0].Change.Artifact.ID != "acme/hours" {
		t.Errorf("a removal = %d %+v", code, as)
	}
	if code, as := s.lines(ann, "GET "+plugins+"/wants", ""); code != 400 || len(as) != 1 || !as[0].Error.Has(wire.CauseRequest) {
		t.Errorf("a wants request without an id = %d %+v; want 400 with request", code, as)
	}
	n := slices.DeleteFunc(s.http.Inventory(), func(l string) bool { return !strings.Contains(l, " "+plugins) })
	if len(n) != 17 {
		t.Errorf("the routes %q", n)
	}
}

// An operation is written twice: as it stands once it has an id, and final. One that is asked for by
// its id is written once it is final.
func TestAnOperationIsAnsweredTwice(t *testing.T) {
	s, f := newManaged(t)
	f.Queue.Next = &reload.Result{Status: reload.Running, Stage: reload.StageApply}
	time.AfterFunc(200*time.Millisecond, func() {
		f.Queue.Finish(1, reload.Result{Status: reload.RolledBack, Generation: 3, Err: reload.ErrVerdict})
	})
	code, as := s.lines(root, "POST "+plugins+"/disable", `{"row": "echo"}`)
	if code != 200 || len(as) != 2 || as[0].Result.Status != reload.Running || as[0].Change != nil || as[1].Result.Status != reload.RolledBack || !as[1].Result.Error.Has(wire.CauseVerdict) ||
		!as[1].Error.Has(wire.CauseSubmission) || !slices.Equal(as[1].Change.IDs, []reload.ID{1}) {
		t.Errorf("the answer = %d %+v", code, as)
	}
	if code, as := s.lines(root, "GET "+plugins+"/operations/1", ""); code != 200 || len(as) != 1 || as[0].Result.Generation != 3 {
		t.Errorf("the operation = %d %+v", code, as)
	}
}

// A request that ends before its operation, as http-server ends one whose row restarts, says of it neither
// that it failed nor anything else: the connection is cut, and the client asks for it by its id.
func TestTheAnswerOfARequestThatEndedIsCut(t *testing.T) {
	for route, body := range map[string]string{"/enable": `{"row": "echo"}`, "/purge": `{"id": "acme/ledger"}`} {
		s, f := newManaged(t)
		f.Queue.Next = &reload.Result{Status: reload.Running}
		f.Approve("acme/ledger")
		ctx, ends := context.WithCancel(t.Context())
		cut := make(chan struct{})
		f.Dropping(func() { ends(); <-cut })
		r := httptest.NewRequestWithContext(ctx, nethttp.MethodPost, plugins+route, strings.NewReader(body))
		r.Header.Set("As", root)
		go func() {
			for route == "/enable" && len(f.Queue.Submissions()) == 0 {
				time.Sleep(time.Millisecond)
			}
			if route == "/enable" {
				ends()
			}
		}()
		got := func() (p any) {
			defer close(cut)
			defer func() {
				if v := recover(); v != nil {
					p = v
				}
			}()
			b, _ := io.ReadAll(s.http.Do(httpdef.Internal, r).Body)
			return string(b)
		}()
		if got != nethttp.ErrAbortHandler || strings.Contains(s.log.String(), "a plugin operation failed") {
			t.Errorf("%s of a request that ended = %v; want a cut connection and no failure in the log:\n%s", route, got, s.log)
		}
	}
}

// What is refused before an operation has an id has a status of its own, and its causes in the body,
// which are those that the last line of an operation has.
func TestARefusalHasAStatusAndItsCauses(t *testing.T) {
	for what, c := range map[string]struct {
		route, body string
		script      func(*managerfake.Fake)
		code        int
		cause       string
	}{
		"a body that is no object":         {"POST " + plugins + "/enable", `[]`, nil, 400, wire.CauseRequest},
		"a field that names a tenant":      {"POST " + plugins + "/enable", `{"row": "echo", "tenant": "globex"}`, nil, 400, wire.CauseRequest},
		"a body over the bound":            {"POST " + plugins + "/enable", `{"row": "` + strings.Repeat("x", 4096) + `"}`, nil, 400, wire.CauseRequest},
		"no row":                           {"POST " + plugins + "/enable", `{}`, nil, 400, wire.CauseRequest},
		"a path":                           {"POST " + plugins + "/inspect", `{"spec": "/etc"}`, nil, 400, wire.CauseRequest},
		"a number that is none":            {"GET " + plugins + "/operations/x", "", nil, 400, wire.CauseRequest},
		"an operation that nobody made":    {"GET " + plugins + "/operations/9", "", nil, 404, wire.CauseUnknown},
		"an act that nobody made":          {"GET " + plugins + "/acts/" + actID, "", nil, 404, wire.CauseUnknown},
		"a review body with a tenant":      {"POST " + plugins + "/review", `{"spec": "` + spec + `", "tenant": "globex"}`, nil, 400, wire.CauseRequest},
		"an act body with a tenant":        {"POST " + plugins + "/acts", `{"id": "` + actID + `", "tenant": "globex"}`, nil, 400, wire.CauseRequest},
		"a setting with an unknown field":  {"POST " + plugins + "/acts", `{"id":"` + actID + `","do":"plugin.configure","settings":[{"row":"echo","tenant":"globex"}]}`, nil, 400, wire.CauseRequest},
		"a settings request with no row":   {"GET " + plugins + "/settings", "", nil, 400, wire.CauseRequest},
		"a row the site did not add":       {"GET " + plugins + "/settings?row=missing", "", nil, 409, wire.CauseNotAdded},
		"a disable of the manager":         {"POST " + plugins + "/disable", `{"row": "plugin-manager"}`, nil, 409, wire.CauseRefused},
		"a purge that nobody approved":     {"POST " + plugins + "/purge", `{"id": "acme/ledger"}`, nil, 409, wire.CauseApproval},
		"a full queue":                     {"POST " + plugins + "/enable", `{"row": "echo"}`, func(f *managerfake.Fake) { f.Queue.SubmitErr = reload.ErrQueueFull }, 429, wire.CauseQueueFull},
		"a process that is no committer":   {"POST " + plugins + "/enable", `{"row": "echo"}`, func(f *managerfake.Fake) { f.Queue.SubmitErr = reload.ErrNotCommitter }, 503, wire.CauseNotCommitter},
		"a tree whose state nobody knows":  {"POST " + plugins + "/enable", `{"row": "echo"}`, func(f *managerfake.Fake) { f.Queue.SubmitErr = reload.ErrStateUnknown }, 503, wire.CauseStateUnknown},
		"a search where no index is named": {"POST " + plugins + "/search", `{"query": ""}`, nil, 200, ""},
	} {
		s, f := newManaged(t)
		if c.script != nil {
			c.script(f)
		}
		code, as := s.lines(root, c.route, c.body)
		if code != c.code || c.cause != "" && (len(as) != 1 || !as[0].Error.Has(c.cause) || as[0].Error.Text == "") {
			t.Errorf("%s = %d %+v; want %d with the cause %q", what, code, as, c.code, c.cause)
		}
	}
	// Where no manager is mounted, as in a process of the api role alone, each says so.
	s := newSite(t, nil)
	s.bind(root, tenants.PlatformAdmin)
	if code, as := s.lines(root, "GET "+plugins, ""); code != 503 || len(as) != 1 || !as[0].Error.Has(wire.CauseClosed) {
		t.Errorf("with no manager = %d %+v", code, as)
	}
}

// unreadable is a manager whose settings and wants errors contain text from a config.
type unreadable struct{ pluginmanager.Manager }

const configText = "text from the config"

func (unreadable) Settings(context.Context, string) (operations.RowSettings, error) {
	return operations.RowSettings{}, errors.New(configText)
}

func (unreadable) Wants(context.Context, string) ([]operations.Want, error) {
	return nil, fmt.Errorf("%w: %s", operations.ErrNotAdded, configText)
}

func TestAConfigReadRefusalDoesNotEchoTheConfig(t *testing.T) {
	s := newSite(t, nil)
	s.bind(root, tenants.PlatformAdmin)
	s.bind(ann, tenants.TenantAdmin)
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/unreadable-settings", Provides: []kernel.AnyKey{pluginmanager.Key},
		Apply: func(c *kernel.Context, _ any) error {
			return pluginmanager.Key.Provide(c, pluginmanager.Manager(unreadable{}))
		}}))
	if code, text := s.asks(root, "GET "+plugins+"/settings?row=echo", ""); code != 500 || strings.Contains(text, configText) {
		t.Errorf("a settings read = %d; want 500 with no config text", code)
	}
	if code, a := s.lines(ann, "GET "+plugins+"/wants?id=acme%2Fecho", ""); code != 409 || len(a) != 1 ||
		!a[0].Error.Has(wire.CauseNotAdded) || strings.Contains(a[0].Error.Text, configText) {
		t.Errorf("a wants read = %d; want 409 with not-added and no config text", code)
	}
	if strings.Contains(s.log.String(), configText) {
		t.Error("a config read left config text in the log")
	}
}

// patched is a manager that refuses a change to a row controlled by a --patch file.
type patched struct{ pluginmanager.Manager }

func (patched) Disable(context.Context, string, pluginmanager.Told, ...string) (operations.Change, error) {
	return operations.Change{}, fmt.Errorf("%w: git.yaml sets enabled of echo", operations.ErrLayer)
}

func TestALayerRefusalIsAConflict(t *testing.T) {
	s := newSite(t, nil)
	s.bind(root, tenants.PlatformAdmin)
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/patched", Provides: []kernel.AnyKey{pluginmanager.Key},
		Apply: func(c *kernel.Context, _ any) error {
			return pluginmanager.Key.Provide(c, pluginmanager.Manager(patched{}))
		}}))
	if code, as := s.lines(root, "POST "+plugins+"/disable", `{"row":"echo"}`); code != nethttp.StatusConflict || len(as) != 1 ||
		!as[0].Error.Has(wire.CauseGit) || !as[0].Error.Has(wire.CauseRefused) {
		t.Errorf("a Git-owned row: %d %+v; want 409 with git and refused", code, as)
	}
}

// half is a manager one of whose indexes does not answer.
type half struct{ pluginmanager.Manager }

func (half) Search(_ context.Context, query string) ([]operations.Found, error) {
	err := errors.New("the index site: connection refused")
	if query == "" {
		return nil, err
	}
	return []operations.Found{{Index: "project", ID: "acme/hours"}}, err
}

// A search says what the other indexes list, and beside it which one did not answer.
func TestASearchSaysWhichIndexFailed(t *testing.T) {
	s := newSite(t, nil)
	s.bind(root, tenants.PlatformAdmin)
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/half", Provides: []kernel.AnyKey{pluginmanager.Key},
		Apply: func(c *kernel.Context, _ any) error {
			return pluginmanager.Key.Provide(c, pluginmanager.Manager(half{}))
		}}))
	for query, want := range map[string]string{"hours": `{"found":[{"index":"project","id":"acme/hours",`, "": `{"found":[]`} {
		code, text := s.asks(root, "POST "+plugins+"/search", `{"query": "`+query+`"}`)
		if want = strings.Replace(want, `{"found"`, `"found"`, 1); code != 200 || !strings.Contains(text, want) || !strings.Contains(text, "the index site: connection refused") {
			t.Errorf("a search for %q = %d %s", query, code, text)
		}
	}
}

// noTree is a manager whose purge finds the tree of its tenant not mounted.
type noTree struct{ pluginmanager.Manager }

func (noTree) Purge(context.Context, pluginmanager.PurgeRequest) (operations.Purged, error) {
	return operations.Purged{}, fmt.Errorf("the directory is away: %w: %w", pluginmanager.ErrApproval, tenanttrees.ErrNoTree)
}

// A purge while the rows of the tenant start is told to come again, keeps the cause of its
// refusal, and shows no text of the error.
func TestAPurgeWhileTheRowsOfTheTenantStart(t *testing.T) {
	s := newSite(t, nil)
	s.bind(root, tenants.PlatformAdmin)
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/no-tree", Provides: []kernel.AnyKey{pluginmanager.Key},
		Apply: func(c *kernel.Context, _ any) error {
			return pluginmanager.Key.Provide(c, pluginmanager.Manager(noTree{}))
		}}))
	r := httptest.NewRequestWithContext(t.Context(), nethttp.MethodPost, plugins+"/purge", strings.NewReader(`{"id": "acme/ledger"}`))
	r.Header.Set("As", root)
	got := s.http.Do(httpdef.Internal, r)
	b, _ := io.ReadAll(got.Body)
	text := string(b)
	var answer pluginmanager.Answer
	if err := json.Unmarshal(b, &answer); err != nil {
		t.Fatalf("the answer %q: %v", text, err)
	}
	if got.StatusCode != nethttp.StatusServiceUnavailable || got.Header.Get("Retry-After") != "1" ||
		!answer.Error.Has(wire.CauseApproval) ||
		!strings.Contains(text, "the rows of the tenant start: try again") || strings.Contains(text, "the directory is away") || strings.Contains(text, tenanttrees.ErrNoTree.Error()) {
		t.Errorf("a purge while the tree starts = %d %q %v; want 503, Retry-After 1, CauseApproval and the words alone", got.StatusCode, text, got.Header)
	}
	if _, err := operations.PurgeAnswer("acme/ledger", nil, answer.Error); !errors.Is(err, operations.ErrRefused) || errors.Is(err, operations.ErrNotPurged) {
		t.Errorf("the purge answer with no purge = %v; want ErrRefused and not ErrNotPurged", err)
	}
}

// Eight requests are open at most, and the next one is told to come again.
func TestThePluginRoutesAreBounded(t *testing.T) {
	s, f := newManaged(t)
	f.Queue.Next = &reload.Result{Status: reload.Running}
	s.asks(root, "GET "+plugins, "")
	done := make(chan int, 8)
	for range 8 {
		go func() { code, _ := s.asks(root, "POST "+plugins+"/disable", `{"row": "echo"}`); done <- code }()
	}
	for end := time.Now().Add(20 * time.Second); len(f.Queue.Submissions()) < 8; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%d operations", len(f.Queue.Submissions()))
		}
	}
	if code, as := s.lines(root, "GET "+plugins, ""); code != 429 || !as[0].Error.Has(wire.CauseBusy) {
		t.Errorf("the ninth request = %d %+v", code, as)
	}
	for id := range 8 {
		f.Queue.Finish(reload.ID(id+1), reload.Result{Status: reload.Passed})
	}
	for range 8 {
		if code := <-done; code != 200 {
			t.Errorf("an operation = %d", code)
		}
	}
	if code, text := s.asks(root, "GET "+plugins, ""); code != 200 {
		t.Error(fmt.Sprint("after them ", code, text))
	}
}
