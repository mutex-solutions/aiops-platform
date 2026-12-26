// SPDX-License-Identifier: Apache-2.0

package signals_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{signals.Key}, Signed: []string{"signal/admit", "signal/normalize"},
		Hooks:   []deftest.Hook{deftest.Gate(signals.Admit), deftest.Waterfall(signals.Normalize)},
		Provide: func(c *kernel.Context) error { return signals.Key.Provide(c, nil) }})
}

func route() signals.Route { return signals.Route{Family: "sample", Auth: signals.Bearer()} }

func TestRouteList(t *testing.T) {
	signed := signals.Signature{Header: "X-Sig", TimeHeader: "X-Time", Window: time.Minute}
	for name, change := range map[string]func(*signals.Route){
		"plain":  func(*signals.Route) {},
		"503":    func(r *signals.Route) { r.Suffix, r.Busy = "two-words", signals.Busy503 },
		"signed": func(r *signals.Route) { r.Auth = signals.HMAC(signed) },
	} {
		r := route()
		change(&r)
		if err := (&signals.RouteList{Routes: []signals.Route{r}}).Check(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, change := range map[string]func(*signals.Route){
		"no auth":               func(r *signals.Route) { r.Auth = signals.Auth{} },
		"busy 500":              func(r *signals.Route) { r.Busy = 500 },
		"no family":             func(r *signals.Route) { r.Family = "" },
		"a suffix like a token": func(r *signals.Route) { r.Suffix = "aiops-in.acme.x" },
		"a suffix of two parts": func(r *signals.Route) { r.Suffix = "a/b" },
		"no header":             func(r *signals.Route) { r.Auth = signals.HMAC(signals.Signature{}) },
		"a time with no window": func(r *signals.Route) { r.Auth = signals.HMAC(signals.Signature{Header: "X", TimeHeader: "T"}) },
		"a window with no time": func(r *signals.Route) { r.Auth = signals.HMAC(signals.Signature{Header: "X", Window: time.Minute}) },
		"another encoding":      func(r *signals.Route) { r.Auth = signals.HMAC(signals.Signature{Header: "X", Encoding: "raw"}) },
		"a map that is refused": func(r *signals.Route) { r.DefaultLabelMap = signals.LabelMap{{To: "service", From: []string{"job"}}} },
		"instance for a machine": func(r *signals.Route) {
			r.DefaultLabelMap = signals.LabelMap{{Kind: "host", From: []string{"instance"}, StripPort: true}}
		},
	} {
		r := route()
		change(&r)
		if err := (&signals.RouteList{Routes: []signals.Route{r}}).Check(); !errors.Is(err, signals.ErrRoute) {
			t.Errorf("%s: %v, want ErrRoute", name, err)
		}
	}
	for name, l := range map[string]*signals.RouteList{"nil": nil, "none": {}, "twice": {Routes: []signals.Route{route(), route()}}} {
		if err := l.Check(); !errors.Is(err, signals.ErrRoute) {
			t.Errorf("%s: %v, want ErrRoute", name, err)
		}
	}
	if r := route(); r.BusyCode() != 429 || r.Path("row") != "/v1/ingest/row" || (signals.Route{Suffix: "s", Busy: 503}).Path("row") != "/v1/ingest/row/s" {
		t.Errorf("the busy answer is %d and the path %s", r.BusyCode(), r.Path("row"))
	}
}

// The refusals of ADR-047 decision 79, in the default map of a family and in that of a tenant.
func TestAMapThatIsRefused(t *testing.T) {
	from := func(s ...string) []string { return s }
	tenant := func(row string, r signals.Rule) error {
		return signals.Map{Kind: signals.Labels, Row: row, Labels: signals.LabelMap{r}}.Check()
	}
	for name, r := range map[string]signals.Rule{
		"job as a service":           {To: "service", From: from("service", "job")},
		"job as a host":              {Kind: entity.Host, From: from("job")},
		"the alert as a service":     {To: "service", From: from("alertname")},
		"cluster as a service":       {To: "service", From: from("cluster")},
		"namespace as a host":        {Kind: entity.Host, From: from("namespace")},
		"env as a host name":         {To: "host_name", From: from("env")},
		"severity as a workload":     {To: "workload", From: from("severity")},
		"priority as a cluster":      {To: "cluster", From: from("priority")},
		"a text as a service":        {To: "service", From: from("summary")},
		"rule_id as a target":        {To: "rule_id", From: from("rule")},
		"rule_pack as a target":      {To: "rule_pack", From: from("rule")},
		"signal_type as a target":    {To: "signal_type", From: from("type")},
		"pillar as a target":         {To: "pillar", From: from("team")},
		"a key-only kind":            {Kind: entity.Unmapped, From: from("id")},
		"an unknown kind":            {Kind: "pod", From: from("pod")},
		"an unknown label":           {To: "team", From: from("team")},
		"both":                       {To: "service", Kind: entity.Host, From: from("x")},
		"neither":                    {From: from("x")},
		"no source":                  {To: "service"},
		"instance as a service":      {To: "service", From: from("instance")},
		"instance and its port":      {Kind: entity.Host, From: from("instance")},
		"instance as the label node": {To: "node", From: from("instance"), StripPort: true},
	} {
		if err := (signals.LabelMap{r}).CheckDefault(); !errors.Is(err, signals.ErrMap) {
			t.Errorf("%s in a default map: %v, want ErrMap", name, err)
		}
		for _, row := range []string{"", "ingest"} {
			if err := tenant(row, r); !errors.Is(err, signals.ErrMap) {
				t.Errorf("%s in the map of a tenant for the row %q: %v, want ErrMap", name, row, err)
			}
		}
	}
	// The one difference: instance as a host, for one source.
	instance := signals.Rule{Kind: entity.Host, From: from("instance"), StripPort: true}
	if err := (signals.LabelMap{instance}).CheckDefault(); !errors.Is(err, signals.ErrMap) {
		t.Errorf("instance in a default map: %v, want ErrMap", err)
	}
	if err := tenant("", instance); !errors.Is(err, signals.ErrMap) {
		t.Errorf("instance in the map of every row: %v, want ErrMap", err)
	}
	if err := tenant("ingest", instance); err != nil {
		t.Errorf("instance in the map of one row: %v", err)
	}
	for name, r := range map[string]signals.Rule{"a service": {To: "service", From: from("app")}, "a pod": {To: "resource", From: from("pod", "instance")}, "a tier": {To: "severity", From: from("priority")},
		"a server": {Kind: entity.Host, From: from("server")}} {
		if err := (signals.LabelMap{r}).CheckDefault(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestMapCheck(t *testing.T) {
	for name, m := range map[string]signals.Map{
		"severity":    {Kind: signals.Severities, Words: map[string]string{"P1": "critical"}},
		"criticality": {Kind: signals.Criticalities, Words: map[string]string{"service:prod/shop/cart": "high"}},
		"no entry":    {Kind: signals.Labels},
	} {
		if err := m.Check(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, m := range map[string]signals.Map{
		"no kind":                      {},
		"a severity nobody has":        {Kind: signals.Severities, Words: map[string]string{"P1": "fatal"}},
		"a criticality nobody has":     {Kind: signals.Criticalities, Words: map[string]string{"host:ext/a": "vital"}},
		"an entity that is none":       {Kind: signals.Criticalities, Words: map[string]string{"cart": "high"}},
		"a key that is no entity":      {Kind: signals.Criticalities, Words: map[string]string{"control:c1": "high"}},
		"a severity map with a row":    {Kind: signals.Severities, Row: "ingest"},
		"a label map with words":       {Kind: signals.Labels, Words: map[string]string{"a": "b"}},
		"a severity map with labels":   {Kind: signals.Severities, Labels: signals.LabelMap{}},
		"a version that never existed": {Kind: signals.Labels, Version: -1},
	} {
		if err := m.Check(); !errors.Is(err, signals.ErrMap) {
			t.Errorf("%s: %v, want ErrMap", name, err)
		}
	}
	m := signals.Map{Words: map[string]string{"P1": "critical", "warn": "info"}}
	for word, want := range map[string]string{"p1": "critical", "warn": "info", "Critical": "critical", "error": "high", "": "warning", "purple": "warning", "none": "info"} {
		if got := m.Severity(word); got != want {
			t.Errorf("the severity of %q is %q, want %q", word, got, want)
		}
	}
}

func ref(t *testing.T, s string) entity.Ref {
	t.Helper()
	r, err := entity.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestNormalized(t *testing.T) {
	family := signals.LabelMap{{To: "service", From: []string{"service", "service_name"}}, {To: "cluster", From: []string{"cluster"}}, {To: "namespace", From: []string{"namespace"}},
		{To: "severity", From: []string{"severity"}}, {Kind: entity.Host, From: []string{"server"}}}
	labels := map[string]string{"service_name": "cart", "cluster": "prod", "namespace": "shop", "severity": "page", "server": "db01", "instance": "192.0.2.3:9100", "job": "node",
		"signal_type": "down", "rule_id": "workload-down", "rule_pack": "workloads", "app": "payments"}
	s := signals.Stored{Signal: signals.Signal{Kind: signals.Alert, Labels: labels}}
	got := signals.Normalized(s, family, signals.Map{})
	want := map[string]string{"service": "cart", "cluster": "prod", "namespace": "shop"}
	if !reflect.DeepEqual(got.Canonical, want) || !reflect.DeepEqual(got.Entities, []entity.Ref{ref(t, "host:ext/db01")}) || got.Severity != "critical" ||
		got.SignalType != "down" || got.RuleID != "workload-down" || got.RulePack != "workloads" || got.Pillar != "incident" || len(got.Maps) != 0 {
		t.Errorf("with the map of the family: %+v", got)
	}
	// The maps of the tenant come after it: that of every row, then that of the row.
	every := signals.Map{Kind: signals.Labels, Version: 3, Labels: signals.LabelMap{{To: "service", From: []string{"app"}}}}
	one := signals.Map{Kind: signals.Labels, Row: "ingest", Version: 2, Labels: signals.LabelMap{{Kind: entity.Host, From: []string{"instance"}, StripPort: true}}}
	got = signals.Normalized(s, family, signals.Map{Version: 5, Words: map[string]string{"page": "high"}}, every, one)
	if got.Canonical["service"] != "payments" || !reflect.DeepEqual(got.Entities, []entity.Ref{ref(t, "host:ext/192.0.2.3")}) || got.Severity != "high" ||
		!reflect.DeepEqual(got.Maps, map[string]int{"label": 3, "label/ingest": 2, "severity": 5}) {
		t.Errorf("with the maps of the tenant: %+v", got)
	}
	if labels["service_name"] != "cart" || len(labels) != 11 {
		t.Errorf("the labels of the sender changed: %v", labels)
	}
	labels["signal_type"] = "burning"
	if got = signals.Normalized(s, family, signals.Map{}); got.SignalType != "" {
		t.Errorf("an unknown type is %q, want none", got.SignalType)
	}
	// A change gains the service that the map of the tenant resolves, and keeps what the sender said.
	on := ref(t, "workload:prod/shop/Deployment/payments-web")
	c := signals.Stored{Signal: signals.Signal{Kind: signals.Change, Labels: labels, Targets: []entity.Ref{on}}}
	got = signals.Normalized(c, family[1:3], signals.Map{}, every)
	if !reflect.DeepEqual(got.Targets, []entity.Ref{on, ref(t, "service:prod/shop/payments")}) || len(c.Targets) != 1 {
		t.Errorf("the targets of a change are %v", got.Targets)
	}
	// Each kind is placed by the canonical labels, or left out.
	where := map[string]string{"cluster": "prod", "namespace": "shop", "workload_kind": "Deployment"}
	for kind, want := range map[entity.Kind]string{entity.Workload: "workload:prod/shop/Deployment/x", entity.Namespace: "namespace:prod/x", entity.Cluster: "cluster:x",
		entity.Service: "service:prod/shop/x", entity.Host: "host:ext/x", entity.Device: "device:x", entity.Datastore: "datastore:x"} {
		m := signals.LabelMap{{Kind: kind, From: []string{"n"}}}
		if _, refs := m.Apply(map[string]string{"n": "x"}, where); !reflect.DeepEqual(refs, []entity.Ref{ref(t, want)}) {
			t.Errorf("a label for a %s gives %v, want %s", kind, refs, want)
		}
	}
	if _, refs := (signals.LabelMap{{Kind: entity.Workload, From: []string{"n"}}}).Apply(map[string]string{"n": "x"}, nil); len(refs) != 0 {
		t.Errorf("a workload that nothing places is %v", refs)
	}
}

func TestAFiringSeparatesTwoResolutions(t *testing.T) {
	at := func(minute int) time.Time { return time.Date(2026, 1, 1, 10, minute, 0, 0, time.UTC) }
	end := func(seen int, first time.Time) signals.Stored {
		return signals.Stored{Signal: signals.Signal{Kind: signals.Alert, State: signals.Resolved}, Seen: at(seen), FirstResolved: first}
	}
	var none time.Time
	for name, c := range map[string]struct {
		old, next    signals.Stored
		firing, want time.Time
	}{
		"joined across the firing": {end(4, at(0)), end(6, none), at(1), at(1)},
		"a new occurrence":         {end(2, at(0)), end(6, none), at(5), at(6)},
		"an older end read late":   {end(6, none), end(0, none), at(5), at(6)},
		"no firing":                {end(2, at(0)), end(6, none), none, at(0)},
	} {
		if got := signals.Joined(c.old, c.next, c.firing); !got.FirstResolved.Equal(c.want) {
			t.Errorf("%s: first heard at %v, want %v", name, got.FirstResolved, c.want)
		}
	}
}

func TestParsedCheck(t *testing.T) {
	alert := func() signals.Signal {
		return signals.Signal{Kind: signals.Alert, State: signals.Resolved, SourceID: "a", IdempotencyKey: "a@1"}
	}
	change := func() signals.Signal {
		s := alert()
		s.Kind, s.State, s.Change = signals.Change, signals.Firing, &signals.ChangeDetail{Outcome: signals.Synced}
		return s
	}
	for name, s := range map[string]signals.Signal{"an alert": alert(), "a change": change()} {
		if err := (&signals.Parsed{Signals: []signals.Signal{s}}).Check(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, change := range map[string]func(*signals.Signal){
		"no kind":                 func(s *signals.Signal) { s.Kind = "" },
		"no state":                func(s *signals.Signal) { s.State = "" },
		"a change that resolves":  func(s *signals.Signal) { *s = change(); s.State = signals.Resolved },
		"a change of no outcome":  func(s *signals.Signal) { *s = change(); s.Change.Outcome = "" },
		"no source id":            func(s *signals.Signal) { s.SourceID = "" },
		"a source id with a nul":  func(s *signals.Signal) { s.SourceID = "SECRET\x00" },
		"a long source id":        func(s *signals.Signal) { s.SourceID = strings.Repeat("SECRET", 1000) },
		"no idempotency key":      func(s *signals.Signal) { s.IdempotencyKey = "" },
		"a target of an alert":    func(s *signals.Signal) { s.Targets = []entity.Ref{ref(t, "host:ext/a")} },
		"a key-only target":       func(s *signals.Signal) { *s = change(); s.Targets = []entity.Ref{ref(t, "control:c1")} },
		"a target that is none":   func(s *signals.Signal) { *s = change(); s.Targets = make([]entity.Ref, 1) },
		"a finding with no words": func(s *signals.Signal) { s.Kind = signals.Finding },
	} {
		s := alert()
		change(&s)
		if err := (&signals.Parsed{Signals: []signals.Signal{alert(), s}}).Check(); !errors.Is(err, signals.ErrPayload) || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: %v, want ErrPayload with nothing of the payload", name, err)
		}
	}
	for name, p := range map[string]*signals.Parsed{"nil": nil, "below zero": {Truncated: -1}, "complete of nothing": {CompleteSnapshot: true}} {
		if err := p.Check(); !errors.Is(err, signals.ErrPayload) {
			t.Errorf("%s: %v, want ErrPayload", name, err)
		}
	}
}

// A time that no JSON holds cannot be stored, also where it is one only in UTC.
func TestATimeThatNothingStores(t *testing.T) {
	last := time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)
	if err := (&signals.Parsed{Signals: []signals.Signal{{Kind: signals.Alert, State: signals.Firing, SourceID: "a", IdempotencyKey: "a", StartsAt: time.Unix(0, 0), EndsAt: last}}, Snapshot: &signals.Snapshot{}}).Check(); err != nil {
		t.Errorf("the last time that there is: %v", err)
	}
	{
		for name, year := range map[string]time.Time{"after the last year": time.Date(9999, 12, 31, 23, 59, 59, 0, time.FixedZone("", -3600)), "before the first": time.Date(0, 1, 1, 0, 0, 0, 0, time.FixedZone("", 3600))} {
			for field, p := range map[string]*signals.Parsed{
				"startsAt": {Signals: []signals.Signal{{Kind: signals.Alert, State: signals.Firing, SourceID: "a", IdempotencyKey: "a", StartsAt: year}}},
				"endsAt":   {Signals: []signals.Signal{{Kind: signals.Alert, State: signals.Resolved, SourceID: "a", IdempotencyKey: "a", EndsAt: year}}},
				"takenAt":  {Snapshot: &signals.Snapshot{TakenAt: year}},
			} {
				if err := p.Check(); !errors.Is(err, signals.ErrPayload) {
					t.Errorf("%s %s: %v, want ErrPayload", field, name, err)
				}
			}
		}
	}
}

// The vectors come from another implementation of HMAC: the first is the hex form of the HMAC-SHA-256 of
// "<time>:<body>", as the senders document it.
func TestSignature(t *testing.T) {
	const body, key = `{"a":1}`, "secret"
	now := time.Unix(1767225600, 0)
	timed := signals.Signature{Header: "X-Sig", TimeHeader: "X-Time", Window: 5 * time.Minute}
	with := func(kv ...string) http.Header {
		h := http.Header{}
		for i := 0; i < len(kv); i += 2 {
			h.Set(kv[i], kv[i+1])
		}
		return h
	}
	const sum = "49ab3c128f1be2f37a0a1d2c9f173beba863db1a4f29b469f9f9d76744539bd4"
	good := with("X-Sig", sum, "X-Time", "1767225600")
	for _, at := range []time.Duration{0, 5 * time.Minute, -5 * time.Minute} {
		if err := timed.Verify([]byte(key), good, []byte(body), now.Add(at)); err != nil {
			t.Errorf("signed %s ago: %v", at, err)
		}
	}
	for name, c := range map[string]struct {
		h    http.Header
		key  string
		body string
		at   time.Duration
	}{
		"late":            {good, key, body, 5*time.Minute + time.Second},
		"from the future": {good, key, body, -5*time.Minute - time.Second},
		"another body":    {good, key, body + " ", 0},
		"another key":     {good, "other", body, 0},
		"no key":          {good, "", body, 0},
		"no signature":    {with("X-Time", "1767225600"), key, body, 0},
		"no time":         {with("X-Sig", sum), key, body, 0},
		"another time":    {with("X-Sig", sum, "X-Time", "1767225601"), key, body, 0},
		"no hex":          {with("X-Sig", "zz", "X-Time", "1767225600"), key, body, 0},
	} {
		if err := timed.Verify([]byte(c.key), c.h, []byte(c.body), now.Add(c.at)); !errors.Is(err, signals.ErrSignature) {
			t.Errorf("%s: %v, want ErrSignature", name, err)
		}
	}
	plain := signals.Signature{Header: "X-Sig", Prefix: "sha256="}
	if err := plain.Verify([]byte(key), with("X-Sig", "sha256=aa9e2e3575f5d7098b6caccd790888c36d5fdb63342a73bada2d6a51747a8494"), []byte(body), now); err != nil {
		t.Errorf("a signature of the body: %v", err)
	}
	if err := plain.Verify([]byte(key), with("X-Sig", "aa9e2e3575f5d7098b6caccd790888c36d5fdb63342a73bada2d6a51747a8494"), []byte(body), now); !errors.Is(err, signals.ErrSignature) {
		t.Errorf("a signature with no prefix: %v", err)
	}
	if err := (signals.Signature{Header: "X-Sig", Encoding: signals.Base64}).Verify([]byte(key), with("X-Sig", "qp4uNXX11wmLbKzNeQiIw21f22M0KnO62i1qUXR6hJQ="), []byte(body), now); err != nil {
		t.Errorf("a signature in base64: %v", err)
	}
}

func TestCredential(t *testing.T) {
	text, hash := signals.NewToken("acme")
	if again, _ := signals.NewToken("acme"); again == text || strings.Contains(hash, text) {
		t.Fatal("two tokens are one, or the hash holds the token")
	}
	mux := http.NewServeMux()
	var tenant, got string
	var ok bool
	read := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { tenant, got, ok = signals.Credential(r) })
	mux.Handle("POST /v1/ingest/row", read)
	mux.Handle("POST /v1/ingest/row/{token}", read)
	for name, c := range map[string]struct {
		path    string
		headers []string
		want    bool
	}{
		"the header":        {"/v1/ingest/row", []string{"Bearer " + text}, true},
		"the path":          {"/v1/ingest/row/" + text, nil, true},
		"both":              {"/v1/ingest/row/" + text, []string{"Bearer " + text}, false},
		"two headers":       {"/v1/ingest/row", []string{"Bearer " + text, "Bearer " + text}, false},
		"none":              {"/v1/ingest/row", nil, false},
		"another scheme":    {"/v1/ingest/row", []string{"Basic " + text}, false},
		"another token":     {"/v1/ingest/row", []string{"Bearer aiops-vk.acme.x"}, false},
		"a tenant of no id": {"/v1/ingest/row", []string{"Bearer " + strings.Replace(text, "acme", "Ac/me", 1)}, false},
	} {
		r := httptest.NewRequest(http.MethodPost, c.path, nil)
		r.Header["Authorization"] = c.headers
		mux.ServeHTTP(httptest.NewRecorder(), r)
		if ok != c.want || ok && (tenant != "acme" || got != hash) {
			t.Errorf("%s: %q, %q, %v", name, tenant, got, ok)
		}
	}
}
