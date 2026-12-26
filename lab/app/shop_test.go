// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"go.yaml.in/yaml/v3"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	logsv1 "go.opentelemetry.io/proto/otlp/logs/v1"
	metricsv1 "go.opentelemetry.io/proto/otlp/metrics/v1"
	tracev1 "go.opentelemetry.io/proto/otlp/trace/v1"
)

// schema is that of the manifest of the database, which its first start runs.
func schema(t testing.TB) string {
	t.Helper()
	f, err := os.Open("../estate/apps/shop/shop-db.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for d := yaml.NewDecoder(f); ; {
		var doc struct {
			Kind string
			Data map[string]string
		}
		if err := d.Decode(&doc); err != nil {
			t.Fatalf("the manifest of the database has no schema: %v", err)
		}
		if sql := doc.Data["20-schema.sql"]; doc.Kind == "ConfigMap" && sql != "" {
			return sql
		}
	}
}

// database is an empty shop on a real PostgreSQL: the address for the role shop, which may open most
// connections at a time, and that of the superuser.
func database(t testing.TB, most int) (shop, admin string) {
	t.Helper()
	dsn := os.Getenv("AIOPS_TEST_DSN")
	if dsn == "" {
		t.Skip("AIOPS_TEST_DSN is unset: the shop runs on a real PostgreSQL")
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	do := func(at string, all ...string) {
		t.Helper()
		c, err := pgx.Connect(context.Background(), at)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close(context.Background())
		for _, q := range all {
			if _, err := c.Exec(context.Background(), q); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
	}
	name := fmt.Sprintf("shop_%d", time.Now().UnixNano())
	do(dsn, "DO $$ BEGIN CREATE ROLE shop LOGIN; EXCEPTION WHEN duplicate_object THEN NULL; END $$", fmt.Sprintf("CREATE DATABASE %s CONNECTION LIMIT %d", name, most))
	t.Cleanup(func() { do(dsn, "DROP DATABASE "+name+" WITH (FORCE)") })
	u.Path = "/" + name
	admin = u.String()
	do(admin, schema(t))
	u.User = url.User("shop")
	return u.String(), admin
}

// buffer is what a shop writes on standard output.
type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) { b.mu.Lock(); defer b.mu.Unlock(); return b.b.Write(p) }
func (b *buffer) String() string              { b.mu.Lock(); defer b.mu.Unlock(); return b.b.String() }

func port(t testing.TB) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// running is one role of the shop.
type running struct {
	t       testing.TB
	at      string
	env     map[string]string
	out     *buffer
	stopped func() error
}

func start(t testing.TB, env map[string]string, args ...string) *running {
	t.Helper()
	r := &running{t: t, at: port(t), env: map[string]string{"SHOP_CONTROL": port(t)}, out: &buffer{}}
	for k, v := range env {
		r.env[k] = v
	}
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() {
		ended <- run(ctx, append([]string{args[0], "--listen=" + r.at}, args[1:]...), func(k string) string { return r.env[k] }, r.out)
	}()
	var once sync.Once
	var err error
	r.stopped = func() error {
		once.Do(func() { cancel(); err = <-ended })
		return err
	}
	t.Cleanup(func() {
		if err := r.stopped(); err != nil {
			t.Errorf("shop %v ends with %v", args, err)
		}
		if t.Failed() {
			t.Logf("shop %v:\n%s", args, r.out)
		}
	})
	return r
}

func (r *running) ready() bool {
	res, err := http.Get("http://" + r.at + "/readyz")
	if err != nil {
		return false
	}
	res.Body.Close()
	return res.StatusCode == http.StatusOK
}

// shop runs a command of the shop beside r, as kubectl exec does.
func (r *running) shop(args ...string) (string, error) {
	var out bytes.Buffer
	err := run(context.Background(), args, func(k string) string { return r.env[k] }, &out)
	return out.String(), err
}

func (r *running) turn(args ...string) {
	r.t.Helper()
	if _, err := r.shop(append([]string{"switch"}, args...)...); err != nil {
		r.t.Fatalf("switch %v: %v", args, err)
	}
}

func await(t testing.TB, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not in 30 s: %s", what)
		}
	}
}

func count(t testing.TB, dsn, query string) (n int) {
	t.Helper()
	c, err := pgx.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(context.Background())
	if err := c.QueryRow(t.Context(), query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// collector takes what a shop tells, and reads it by the schema of OTLP.
type collector struct {
	*httptest.Server
	mu    sync.Mutex
	lines []string
	names map[string]bool   // of the series
	spans map[string]string // the name of each span by its trace and its id
	kids  [][2]string       // the parent of a span, as a key of spans, and the name of the child
	bad   error
}

func newCollector(t testing.TB) *collector {
	c := &collector{names: map[string]bool{}, spans: map[string]string{}}
	c.Server = httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		defer c.mu.Unlock()
		c.bad = errors.Join(c.bad, c.read(r.URL.Path, b))
	}))
	t.Cleanup(c.Close)
	return c
}

// hexIDs turns the ids of a line or a span, which the JSON form of OTLP has in hexadecimal digits, into the
// base64 that the general JSON form of protobuf reads.
var hexIDs = regexp.MustCompile(`"(traceId|spanId|parentSpanId)":"([0-9a-f]*)"`)

func (c *collector) read(path string, b []byte) error {
	var bad error
	b = hexIDs.ReplaceAllFunc(b, func(m []byte) []byte {
		p := hexIDs.FindSubmatch(m)
		if n := len(p[2]); n != 0 && n != 16 && n != 32 {
			bad = fmt.Errorf("an id of %d digits", n)
		}
		raw := make([]byte, len(p[2])/2)
		_, _ = fmt.Sscanf(string(p[2]), "%x", &raw)
		id, _ := json.Marshal(raw)
		return fmt.Appendf(nil, `"%s":%s`, p[1], id)
	})
	into := func(m proto.Message) error { return errors.Join(bad, protojson.Unmarshal(b, m)) }
	switch path {
	case "/v1/logs":
		var in logsv1.LogsData
		if err := into(&in); err != nil {
			return err
		}
		for _, r := range in.ResourceLogs[0].ScopeLogs[0].LogRecords {
			c.lines = append(c.lines, in.ResourceLogs[0].Resource.Attributes[1].Value.GetStringValue()+": "+r.Body.GetStringValue())
		}
	case "/v1/traces":
		var in tracev1.TracesData
		if err := into(&in); err != nil {
			return err
		}
		for _, s := range in.ResourceSpans[0].ScopeSpans[0].Spans {
			c.spans[fmt.Sprintf("%x/%x", s.TraceId, s.SpanId)] = s.Name
			c.kids = append(c.kids, [2]string{fmt.Sprintf("%x/%x", s.TraceId, s.ParentSpanId), s.Name})
		}
	case "/v1/metrics":
		var in metricsv1.MetricsData
		if err := into(&in); err != nil {
			return err
		}
		for _, m := range in.ResourceMetrics[0].ScopeMetrics[0].Metrics {
			c.names[m.Name] = true
		}
	default:
		return errors.New("a post to " + path)
	}
	return nil
}

// A visit becomes an order, the order is sent, and the report counts it. Each of the three signals is there,
// and the trace of a visit goes through the front to the service of the orders.
func TestTheShopSellsOnDSN(t *testing.T) {
	db, admin := database(t, 30)
	c := newCollector(t)
	env := map[string]string{"DATABASE_URL": db, "OTEL_EXPORTER_OTLP_ENDPOINT": c.URL}
	orders := start(t, env, "orders")
	front := start(t, map[string]string{"ORDERS_URL": "http://" + orders.at, "OTEL_EXPORTER_OTLP_ENDPOINT": c.URL}, "front")
	worker := start(t, env, "worker", "--round=20ms")
	for name, r := range map[string]*running{"orders": orders, "front": front, "worker": worker} {
		await(t, name+" is ready", r.ready)
	}
	visitors := start(t, map[string]string{"FRONT_URL": "http://" + front.at, "OTEL_EXPORTER_OTLP_ENDPOINT": c.URL}, "visitors", "--rate=50")
	await(t, "ten orders are sent", func() bool { return count(t, admin, "SELECT count(*) FROM orders WHERE sent_at IS NOT NULL") >= 10 })
	var out buffer
	if err := run(t.Context(), []string{"report"}, func(k string) string { return env[k] }, &out); err != nil || !regexp.MustCompile(`the report of the day: [1-9][0-9]+ orders with`).MatchString(out.String()) {
		t.Errorf("report: %v, %s", err, &out)
	}
	if _, err := worker.shop("note", "nothing to do 0190a5c27d1e7c3b"); err != nil || !strings.Contains(worker.out.String(), `"msg":"nothing to do 0190a5c27d1e7c3b"`) {
		t.Errorf("note: %v, %s", err, worker.out)
	}
	for _, r := range []*running{visitors, front, orders, worker} { // each tells the rest as it ends
		if err := r.stopped(); err != nil {
			t.Error(err)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.bad != nil {
		t.Fatalf("the collector cannot read what the shop tells: %v", c.bad)
	}
	for _, line := range []string{"orders: the shop takes orders", "front: the front is open", "worker: nothing to do 0190a5c27d1e7c3b"} {
		if !slices.Contains(c.lines, line) {
			t.Errorf("no line %q in %q", line, c.lines)
		}
	}
	for _, name := range []string{"shop.requests", "shop.request.seconds", "shop.orders.sent", "shop.orders.waiting", "shop.visits", "shop.database.connections"} {
		if !c.names[name] {
			t.Errorf("no series %s", name)
		}
	}
	for child, parent := range map[string]string{"POST /checkout": "order", "POST /orders": "POST /checkout"} {
		if !slices.ContainsFunc(c.kids, func(k [2]string) bool { return k[1] == child && c.spans[k[0]] == parent }) {
			t.Errorf("no span %s below one of %s", child, parent)
		}
	}
}

// The three faults that no deployment makes, and the two things that look like one: what each does, and that
// it ends with its switch.
func TestTheSwitchesOnDSN(t *testing.T) {
	db, admin := database(t, 12)
	env := map[string]string{"DATABASE_URL": db}
	report := func() error {
		return run(t.Context(), []string{"report"}, func(k string) string { return env[k] }, io.Discard)
	}
	orders, worker := start(t, env, "orders"), start(t, env, "worker", "--round=20ms", "--patience=300ms")
	await(t, "the shop is ready", func() bool { return orders.ready() && worker.ready() })

	orders.turn("keep-connections", "on")
	await(t, "the report gets no connection", func() bool { err := report(); return err != nil && strings.Contains(err.Error(), "53300") })
	o := order{Item: "tea", Amount: 1}
	if err := post(t.Context(), http.DefaultClient, "http://"+orders.at+"/orders", "", &o); err != nil || !orders.ready() {
		t.Errorf("the service that holds the connections takes no order: %v", err)
	}
	if n := count(t, admin, "SELECT count(*) FROM orders"); n != 1 { // the superuser still gets in
		t.Errorf("%d orders", n)
	}
	orders.turn("keep-connections", "off")
	if err := report(); err != nil {
		t.Errorf("the connections do not come back: %v", err)
	}

	worker.turn("stand-still", "on")
	await(t, "the worker is not ready", func() bool { return !worker.ready() })
	if got, err := worker.shop("switch"); err != nil || got != "shop-closed off\nstand-still on\nstock-take off\n" || !strings.Contains(worker.out.String(), "waits for the lock of the stock") {
		t.Errorf("switch: %q, %v; and the worker says %s", got, err, worker.out)
	}
	worker.turn("stand-still", "off")
	await(t, "the worker is ready again", worker.ready)

	worker.turn("stock-take", "on")
	await(t, "the worker rests", func() bool { return !worker.ready() })
	if err := post(t.Context(), http.DefaultClient, "http://"+orders.at+"/orders", "", &o); err != nil || count(t, admin, "SELECT count(*) FROM orders WHERE sent_at IS NULL") != 1 {
		t.Errorf("the order of a stock take is not kept: %v", err)
	}
	if !strings.Contains(worker.out.String(), "as announced") {
		t.Errorf("the worker does not say why it rests: %s", worker.out)
	}
	worker.turn("stock-take", "off")
	await(t, "the order is sent after it", func() bool {
		return count(t, admin, "SELECT count(*) FROM orders WHERE sent_at IS NULL") == 0 && worker.ready()
	})

	worker.turn("shop-closed", "on")
	var e exit
	if err := report(); !errors.As(err, &e) || e.code != closed || !strings.Contains(err.Error(), "as announced") {
		t.Errorf("the report of a closed shop: %v", err)
	}
	worker.turn("shop-closed", "off")
	if err := report(); err != nil {
		t.Error(err)
	}
	if _, err := worker.shop("switch", "keep-all", "on"); err == nil {
		t.Error("the worker has a switch of the archive")
	}
}

// The archive keeps three files, and each of them with its switch, until the volume is full.
func TestTheArchiveOnDSN(t *testing.T) {
	_, admin := database(t, 30)
	dir := t.TempDir()
	files := func() (n int, size int64) {
		all, _ := filepath.Glob(filepath.Join(dir, "orders-*.csv"))
		for _, f := range all {
			if i, err := os.Stat(f); err == nil {
				size += i.Size()
			}
		}
		return len(all), size
	}
	a := start(t, map[string]string{"DATABASE_URL": admin}, "archive", "--dir="+dir, "--every=20ms", "--room=1000")
	await(t, "three files", func() bool { n, _ := files(); return n == 3 && a.ready() })
	time.Sleep(100 * time.Millisecond)
	if n, _ := files(); n > 3 {
		t.Errorf("%d files are kept", n)
	}
	a.turn("keep-all", "on")
	await(t, "ten files with their room", func() bool { n, size := files(); return n > 10 && size > 5000 })
	if err := os.Chmod(dir, 0o500); err != nil { // as a volume that takes no more
		t.Fatal(err)
	}
	if os.Getuid() != 0 {
		await(t, "an archive that cannot write is not ready", func() bool { return !a.ready() })
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	a.turn("keep-all", "off")
	await(t, "the files are gone and the archive is ready", func() bool { n, _ := files(); return n <= 3 && a.ready() })
}

// What a deployment can get wrong ends the program at once, and says what.
func TestAWrongSettingEndsTheShopOnDSN(t *testing.T) {
	db, _ := database(t, 30)
	other, err := url.Parse(db)
	if err != nil {
		t.Fatal(err)
	}
	other.Path = "/orders"
	for name, c := range map[string]struct {
		args []string
		db   string
		code int
		want string
	}{
		"a database that is not there": {[]string{"orders"}, other.String(), 1, `database \"orders\" does not exist`},
		"a flag of another release":    {[]string{"worker", "--batch=20", "--parallel=4"}, db, 2, "flag provided but not defined: -parallel"},
		"a table that is not there":    {[]string{"report", "--table=orders_2025"}, db, 1, `relation \"orders_2025\" does not exist`},
		"a table that is a statement":  {[]string{"report", "--table=orders; DROP TABLE orders"}, db, 2, "is no name of a table"},
		"no role":                      {[]string{"cashier"}, db, 2, ""},
	} {
		var out buffer
		began := time.Now()
		err := run(t.Context(), c.args, func(k string) string { return map[string]string{"DATABASE_URL": c.db}[k] }, &out)
		code := 1
		var e exit
		if errors.As(err, &e) {
			code = e.code
		}
		if err == nil || code != c.code || !strings.Contains(out.String(), c.want) || time.Since(began) > 10*time.Second {
			t.Errorf("%s: %v with the status %d after %s, and it says %s", name, err, code, time.Since(began), &out)
		}
	}
}
