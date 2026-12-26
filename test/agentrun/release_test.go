// SPDX-License-Identifier: Apache-2.0

package agentrun

import (
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

// released is cmd/aiops of the release, built once: the binary that a site runs, with no plugin of a test.
var released struct {
	sync.Once
	dir string
	err error
}

func release(t testing.TB) string {
	t.Helper()
	released.Do(func() {
		if released.dir, released.err = os.MkdirTemp("", "aiops-release-"); released.err != nil {
			return
		}
		if out, err := exec.Command("go", slices.Concat([]string{"build"}, plugingen.BuildFlags, []string{"-o", released.dir + "/", "github.com/mutex-solutions/aiops-platform/cmd/aiops"})...).CombinedOutput(); err != nil {
			released.err = fmt.Errorf("go build of the release: %w\n%s", err, out)
		}
	})
	if released.err != nil {
		t.Fatal(released.err)
	}
	return filepath.Join(released.dir, "aiops")
}

// shipped is a site that runs a shipped profile on the release: the bundles as they are, and the layer
// that an operator writes. No telemetry stack stands behind it, so stack-provisioning, whose step of a new
// tenant waits for the gateway, is off; test/telemetry has the site with one.
type shipped struct {
	*testing.T
	*harness.Proc
	db     *sqlfake.Bundle
	people *harness.Operators
	series *series
}

// ship starts it with the tenants, the files of the stores and more lines behind the layer.
func ship(t *testing.T, profile string, tenants []string, refs map[string]string, more func(*shipped) string) *shipped {
	t.Helper()
	if testing.Short() {
		t.Skip(harness.SkipMessage)
	}
	dsn, s3 := os.Getenv("AIOPS_TEST_DSN"), os.Getenv("AIOPS_TEST_S3")
	if dsn == "" || s3 == "" {
		t.Skip("AIOPS_TEST_DSN or AIOPS_TEST_S3 is unset: a shipped profile runs on the real stores")
	}
	bin := release(t)
	s := &shipped{T: t, db: sqlfake.New(t), people: harness.NewOperators(t), series: newSeries(t)}
	must := func(errs ...error) {
		t.Helper()
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
	}
	must(smokeboot.ApplyBootstrap(t.Context(), s.db.DSN, s.db.RolePrefix))
	files, err := smokeboot.Refs(s.db.DSN, s.db.RolePrefix, s3)
	must(err)
	for name, text := range refs {
		files[name] = []byte(text)
	}
	dir := t.TempDir()
	for name, data := range files {
		must(os.WriteFile(filepath.Join(dir, name), data, 0o600))
	}
	layer := fmt.Sprintf(`- {id: sql-postgres, config: {dsn: "${file:sql-runtime-dsn}", rolePrefix: %[1]s}}
- {id: sql-platform, config: {platformDsn: "${file:sql-platform-dsn}", migrationDsn: "${file:sql-migration-dsn}", roleAdminDsn: "${file:sql-role-admin-dsn}", rolePrefix: %[1]s}}
- {id: durable, config: {rolePrefix: %[1]s}}
- {id: tenant-lifecycle, config: {tenants: [%[2]s]}}
- {id: gateway-renderer, config: {dir: %[3]q}}
- {id: stack-provisioning, enabled: false}
- {id: telemetry-otlp, enabled: true, config: {metrics: {endpoint: %[4]q}, traces: {endpoint: ""}, logs: {endpoint: ""}}}
`, s.db.RolePrefix, strings.Join(tenants, ", "), t.TempDir(), s.series.URL+"/v1/metrics") + smokeboot.AnyPorts
	if more != nil {
		layer += more(s)
	}
	_, signed, _, err := dist.Load()
	must(err)
	s.Proc, err = harness.Start(t, bin, harness.Options{Profile: profile, Signed: signed, Context: t.Context(), Limits: harness.ReleaseLimits, RefsDir: dir,
		Install: func(home string) error {
			return os.WriteFile(filepath.Join(home, "aiops.patch.yml"), []byte(layer), 0o600)
		}})
	must(err)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the output of the process:\n%s", s.Output())
		}
		s.Release()
	})
	return s
}

// waits returns the rows that are not ACTIVE, with what they wait for.
func (s *shipped) waits(got harness.Snapshot) (out []string) {
	for _, r := range got.Status.Rows {
		if r.State != "ACTIVE" {
			out = append(out, fmt.Sprintf("%s is %s and waits for %q", r.ID, r.State, r.WaitsFor))
		}
	}
	return out
}

// series is a server that takes the metrics of the process as OTLP over HTTP and keeps the last value of
// aiops_inventory_key_up for each key.
type series struct {
	*httptest.Server
	mu sync.Mutex
	up map[string]float64
	n  int
}

func newSeries(t testing.TB) *series {
	s := &series{up: map[string]float64{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := s.take(r); err != nil {
			t.Errorf("an export that nobody can read: %v", err)
		}
	}))
	t.Cleanup(func() { s.CloseClientConnections(); s.Close() })
	return s
}

func (s *series) take(r *http.Request) error {
	body := io.Reader(r.Body)
	if r.Header.Get("Content-Encoding") == "gzip" {
		z, err := gzip.NewReader(r.Body)
		if err != nil {
			return err
		}
		body = z
	}
	b, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// ExportMetricsServiceRequest.resource_metrics, ResourceMetrics.scope_metrics and ScopeMetrics.metrics
	return each(b, []int{1, 2, 2}, func(metric []byte) error {
		name := ""
		if err := each(metric, []int{1}, func(text []byte) error { name = string(text); return nil }); err != nil || name != "aiops_inventory_key_up" {
			return err
		}
		s.n++
		// Metric.gauge and Gauge.data_points
		return each(metric, []int{5, 1}, func(point []byte) error {
			key, value := "", 0.0
			// NumberDataPoint.attributes, KeyValue.value and AnyValue.string_value; the series has one label more, the plugin
			err := each(point, []int{7}, func(pair []byte) error {
				label := ""
				return errors.Join(each(pair, []int{1}, func(text []byte) error { label = string(text); return nil }),
					each(pair, []int{2, 1}, func(text []byte) error {
						if label == "key" {
							key = string(text)
						}
						return nil
					}))
			})
			err = errors.Join(err, each(point, []int{4}, func(b []byte) error { // as_double
				value = math.Float64frombits(binary.LittleEndian.Uint64(b))
				return nil
			}))
			s.up[key] = value
			return err
		})
	})
}

var errMessage = errors.New("it is no protobuf message")

// each calls do for each field of the message b that the numbers of path lead to: its text, or the eight
// bytes of a fixed64.
func each(b []byte, path []int, do func([]byte) error) error {
	for len(b) > 0 {
		tag, n := binary.Uvarint(b)
		if n <= 0 {
			return errMessage
		}
		b = b[n:]
		size := uint64(0)
		switch tag & 7 {
		case 0:
			if _, n = binary.Uvarint(b); n <= 0 {
				return errMessage
			}
			b = b[n:]
			continue
		case 1:
			size = 8
		case 2:
			if size, n = binary.Uvarint(b); n <= 0 {
				return errMessage
			}
			b = b[n:]
		case 5:
			size = 4
		default:
			return errMessage
		}
		if size > uint64(len(b)) {
			return errMessage
		}
		field := b[:size]
		b = b[size:]
		if int(tag>>3) != path[0] {
			continue
		}
		var err error
		if len(path) > 1 {
			err = each(field, path[1:], do)
		} else {
			err = do(field)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *series) last() (map[string]float64, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.up), s.n
}

// whole waits until every row of the process that is on is ACTIVE.
func (s *shipped) whole() {
	s.Helper()
	got, ok := s.Until(time.Minute, func(got harness.Snapshot) bool { return got.Running() && got.Status.Ready && len(s.waits(got)) == 0 })
	if !ok {
		s.Fatalf("the site is %s, ready: %t, and of its %d rows\n%s", got.Status.Phase, got.Status.Ready, len(got.Status.Rows), strings.Join(s.waits(got), "\n"))
	}
}

// holds waits until the database answers query with want.
func (s *shipped) holds(what, query string, want ...string) {
	s.Helper()
	var got []string
	var err error
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if got, err = smokeboot.Column(s.Context(), s.db, query); err == nil && slices.Equal(got, want) {
			return
		}
	}
	s.Fatalf("%s: the database holds %q, %v; want %q", what, got, err, want)
}

// pagePath holds the site to the rule PagePathBroken, which fires for a key that reads 0 (ADR-021 decision
// 5): the process exports each key on the way of a page, and each reads 1.
func (s *shipped) pagePath() {
	s.Helper()
	keys := []string{"http", "sql", "jobs", "events", "signals", "notifiers", "pii", "audit", "oncallProviders"}
	_, before := s.series.last()
	for end := time.Now().Add(time.Minute); ; time.Sleep(100 * time.Millisecond) {
		up, n := s.series.last()
		well := n > before // a sample from now on, since the first may be of a site that boots
		for _, k := range keys {
			well = well && up[k] == 1
		}
		if well && len(up) == len(keys) {
			return
		}
		if time.Now().After(end) {
			s.Fatalf("after %d exports aiops_inventory_key_up reads %v, want 1 for each of %q", n, up, keys)
		}
	}
}

// TestTheShippedProfilesAreWhole: each server profile of the release has every row ACTIVE on the release
// binary, but for stack-provisioning, which ship turns off and test/telemetry holds with its gateway, and
// the rule on the page path has nothing to say of it.
func TestTheShippedProfilesAreWhole(t *testing.T) {
	for _, profile := range []string{"self-host-full", "aiops-only", "dev"} {
		t.Run(profile, func(t *testing.T) {
			s := ship(t, profile, []string{"default"}, nil, nil)
			s.whole()
			s.pagePath()
			if code := s.Stop(30 * time.Second); code != 0 {
				t.Errorf("the process ends with %d", code)
			}
		})
	}
}
