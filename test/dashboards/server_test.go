// SPDX-License-Identifier: Apache-2.0

package dashboards

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mutex-solutions/aiops-platform/plugins/annotator"
	annotations "github.com/mutex-solutions/aiops-platform/sdk/def/annotations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/annotations/v0/conformance"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	eventsfake "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/fake"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// homeVar names the directory of the pinned dashboard server, which make dashboard-suite fetches by its
// SHA-256. The cases of this file are skipped where it names none, and there a skip fails.
const homeVar = "AIOPS_DASHBOARD_SERVER"

// server is the pinned dashboard server with the provisioning files of the release.
type server struct {
	*testing.T
	url string
	out *bytes.Buffer
}

func newServer(t *testing.T, db *pgx.ConnConfig) *server {
	t.Helper()
	home := os.Getenv(homeVar)
	if home == "" {
		t.Skipf("%s names no server: make dashboard-suite runs this", homeVar)
	}
	home, err := filepath.Abs(home)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name, text string) {
		name = filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const from = root + "/deploy/compose/config/dashboard-ui"
	files, _ := filepath.Glob(from + "/*/*.yaml")
	if len(files) != 2 {
		t.Fatalf("the provisioning files are %v", files)
	}
	boards, err := filepath.Abs(root + "/dist/bundles/aiops-dashboards/dashboards")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files { // as the compose file mounts them, at paths of this test
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.NewReplacer("/run/aiops-tls/", dir+"/run/", "/run/aiops/", dir+"/run/", "/etc/aiops/dashboards", boards).Replace(string(b))
		if rest, _ := filepath.Rel(from, f); strings.HasPrefix(rest, "datasources") && db != nil {
			at := net.JoinHostPort(db.Host, fmt.Sprint(db.Port))
			if strings.HasPrefix(db.Host, "/") { // the directory of a socket, at the usual port
				at = db.Host
			}
			write("run/kernel-db-address", at)
			// The test has a database and a role prefix of its own.
			text = strings.NewReplacer("user: aiops_s_reader_login", "user: "+db.User, "database: aiops", "database: "+db.Database).Replace(text)
			write("provisioning/"+rest, text)
		} else {
			write("run/kernel-db-address", "127.0.0.1:1")
			write("provisioning/"+rest, text)
		}
	}
	for name, text := range map[string]string{"service-token": "", "ca.pem": "", "kernel-db-sslmode": "disable", "kernel-db-password": "x"} {
		write("run/"+name, text)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &server{T: t, url: "http://" + l.Addr().String(), out: &bytes.Buffer{}}
	_ = l.Close() // the port is the server's now
	_, port, _ := net.SplitHostPort(l.Addr().String())
	cmd := exec.Command(filepath.Join(home, "bin", "grafana"), "server", "--homepath", home)
	cmd.Dir, cmd.Stdout, cmd.Stderr = home, s.out, s.out
	cmd.Env = append(os.Environ(), "GF_PATHS_DATA="+dir+"/data", "GF_PATHS_LOGS="+dir+"/logs", "GF_PATHS_PLUGINS="+dir+"/plugins", "GF_PATHS_PROVISIONING="+dir+"/provisioning",
		"GF_SERVER_HTTP_ADDR=127.0.0.1", "GF_SERVER_HTTP_PORT="+port, "GF_SECURITY_ADMIN_PASSWORD=admin", "GF_ANALYTICS_REPORTING_ENABLED=false", "GF_ANALYTICS_CHECK_FOR_UPDATES=false",
		"GF_ANALYTICS_CHECK_FOR_PLUGIN_UPDATES=false", "GF_NEWS_NEWS_FEED_ENABLED=false", "GF_PLUGINS_PREINSTALL_DISABLED=true")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() {
			b := s.out.Bytes()
			t.Logf("the dashboard server wrote\n%s", b[max(0, len(b)-6000):])
		}
	})
	for end := time.Now().Add(2 * time.Minute); ; time.Sleep(200 * time.Millisecond) {
		if code, _ := s.try(http.MethodGet, "/api/health", 0, nil, nil); code == http.StatusOK {
			return s
		}
		if time.Now().After(end) {
			t.Fatal("the dashboard server does not answer within two minutes")
		}
	}
}

// try calls the API as the administrator, in the organisation org or in the first one.
func (s *server) try(method, path string, org int64, body, answer any) (int, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	r, err := http.NewRequestWithContext(s.Context(), method, s.url+path, bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	r.SetBasicAuth("admin", "admin")
	r.Header.Set("Content-Type", "application/json")
	if org != 0 {
		r.Header.Set("X-Grafana-Org-Id", fmt.Sprint(org))
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	b, err = io.ReadAll(res.Body)
	if err == nil && answer != nil {
		err = json.Unmarshal(b, answer)
	}
	if err == nil && res.StatusCode/100 != 2 {
		err = fmt.Errorf("%d %s", res.StatusCode, b)
	}
	return res.StatusCode, err
}

func (s *server) call(method, path string, org int64, body, answer any) {
	s.Helper()
	if _, err := s.try(method, path, org, body, answer); err != nil {
		s.Fatalf("%s %s: %v", method, path, err)
	}
}

// The pinned server takes the provisioning files as the compose file and the chart hand them over: each data
// source and each dashboard is there and read-only, the check of the source of the kernel passes, and each
// query on the kernel, sent as the page sends it, comes back with a table that is not empty.
func TestThePinnedServerProvisionsTheDashboards(t *testing.T) {
	if os.Getenv(homeVar) == "" {
		newServer(t, nil)
	}
	k := newSite(t)
	s := newServer(t, k.reader.Config())
	var found []struct{ UID, FolderTitle string }
	s.call(http.MethodGet, "/api/search?type=dash-db", 0, nil, &found)
	all := boards(t)
	if len(found) != len(all) {
		t.Errorf("the server has %+v, want %d dashboards", found, len(all))
	}
	for uid, d := range all {
		var got struct {
			Dashboard struct{ Panels []json.RawMessage }
			Meta      struct{ Provisioned bool }
		}
		s.call(http.MethodGet, "/api/dashboards/uid/"+uid, 0, nil, &got)
		if !got.Meta.Provisioned || len(got.Dashboard.Panels) != len(d.Panels) {
			t.Errorf("%s: provisioned %t, with %d panels, want %d", d.file, got.Meta.Provisioned, len(got.Dashboard.Panels), len(d.Panels))
		}
		for _, p := range d.Panels {
			if code, err := s.try(http.MethodGet, "/api/datasources/uid/"+p.Datasource.UID, 0, nil, nil); err != nil {
				t.Errorf("%s: the data source %s of %q: %d, %v", d.file, p.Datasource.UID, p.Title, code, err)
			}
		}
		for what, q := range d.queries() {
			format := "table"
			for _, p := range d.Panels {
				if p.Title == what {
					format = p.Targets[0].Format
				}
			}
			var out struct {
				Results map[string]struct {
					Error  string
					Frames []struct{ Data struct{ Values [][]any } }
				}
			}
			now := time.Now()
			_, err := s.try(http.MethodPost, "/api/ds/query", 0, map[string]any{"from": fmt.Sprint(now.Add(-7 * 24 * time.Hour).UnixMilli()), "to": fmt.Sprint(now.Add(time.Minute).UnixMilli()),
				"queries": []any{map[string]any{"refId": "A", "datasource": map[string]string{"uid": "kernel"}, "rawSql": plain(q, false), "format": format, "maxDataPoints": 100, "intervalMs": 60000}}}, &out)
			a := out.Results["A"]
			if err != nil || a.Error != "" || len(a.Frames) == 0 || len(a.Frames[0].Data.Values) == 0 || len(a.Frames[0].Data.Values[0]) == 0 {
				t.Errorf("%s: %q: %v, %s, %d frames", d.file, what, err, a.Error, len(a.Frames))
			}
		}
	}
	var plugin struct {
		Type string
		Info struct{ Version string }
	}
	s.call(http.MethodGet, "/api/plugins/grafana-postgresql-datasource/settings", 0, nil, &plugin)
	t.Logf("the plugin of the data source of the kernel is at %s", plugin.Info.Version)
	var health struct{ Status, Message string }
	s.call(http.MethodGet, "/api/datasources/uid/kernel/health", 0, nil, &health)
	if health.Status != "OK" {
		t.Errorf("the check of the data source of the kernel is %+v", health)
	}
	// What a viewer writes himself gets no further than the panels.
	if _, err := s.try(http.MethodPost, "/api/ds/query", 0, map[string]any{"from": "now-1h", "to": "now", "queries": []any{map[string]any{"refId": "A", "datasource": map[string]string{"uid": "kernel"}, "rawSql": "SELECT * FROM casefile.incident", "format": "table"}}}, nil); err == nil {
		t.Error("a query of a table of a plugin is answered")
	}
}

// token makes a service account of the role in the organisation and returns a token of it, as an operator
// does.
func (s *server) token(org int64, role string) string {
	s.Helper()
	var account struct{ ID int64 }
	s.call(http.MethodPost, "/api/serviceaccounts", org, map[string]string{"name": "aiops annotations " + role, "role": role}, &account)
	var made struct{ Key string }
	s.call(http.MethodPost, fmt.Sprintf("/api/serviceaccounts/%d/tokens", account.ID), org, map[string]string{"name": "annotator"}, &made)
	return made.Key
}

var anchor = regexp.MustCompile(`(?s)^(.*)\n<a href="([^"<>]*)">[^<>]*</a>$`)

// The row passes the suite of its definition on the pinned server, with an organisation for each tenant, by
// a service account that is an Editor. The token of a Viewer writes nothing.
func TestTheAnnotatorOnThePinnedServer(t *testing.T) {
	s := newServer(t, nil)
	n, orgOf := 0, map[string]int64{} // of the last mount
	mount := func(t *testing.T, role string) *conformance.Env {
		n++
		orgs := map[string]int64{}
		orgOf = orgs
		root := kerneltest.New(t)
		_, dials := dialerfake.New()
		_, scrubs := piifake.New()
		_, relay := eventsfake.New()
		_, work := jobsfake.New()
		held, keeps := secretsfake.New()
		held.Modules(func(kernel.Entry, string) (launch.ModuleInfo, bool) {
			return launch.ModuleInfo{Scope: annotator.ID}, true
		})
		for _, tenant := range []string{"acme", "globex"} {
			var org struct{ OrgID int64 }
			s.call(http.MethodPost, "/api/orgs", 0, map[string]string{"name": fmt.Sprintf("%s-%d", tenant, n)}, &org)
			orgs[tenant] = org.OrgID
			held.Seed(tenant, annotator.ID, "", "annotation-token", []byte(s.token(org.OrgID, role)))
		}
		kerneltest.Mount(root, dials, scrubs, relay, work, keeps)
		var down atomic.Bool
		to, _ := url.Parse(s.url)
		proxy := httputil.NewSingleHostReverseProxy(to)
		front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if down.Load() {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			proxy.ServeHTTP(w, r)
		}))
		t.Cleanup(front.Close)
		fiber := root.Plugin(annotator.Plugin, map[string]any{"url": front.URL})
		if err := fiber.Await(t.Context()); err != nil {
			t.Fatal(err)
		}
		return &conformance.Env{Root: root, Provider: fiber,
			Away: down.Store,
			Shown: func(tenant string) (out []conformance.Shown) {
				type mark struct {
					ID, Time, TimeEnd int64
					Tags              []string
					Text              string
				}
				var all []mark
				s.call(http.MethodGet, "/api/annotations?type=annotation&limit=100", orgs[tenant], nil, &all)
				slices.SortFunc(all, func(a, b mark) int { return int(a.ID - b.ID) })
				for _, a := range all {
					x := conformance.Shown{At: time.UnixMilli(a.Time).UTC(), Text: a.Text, Tags: a.Tags}
					if a.TimeEnd != a.Time {
						x.Until = time.UnixMilli(a.TimeEnd).UTC()
					}
					if m := anchor.FindStringSubmatch(a.Text); m != nil {
						x.Text, x.Link = m[1], html.UnescapeString(m[2])
					}
					x.Text = html.UnescapeString(x.Text)
					out = append(out, x)
				}
				return out
			}}
	}
	conformance.Run(t, func(t *testing.T) *conformance.Env { return mount(t, "Editor") })
	// The marks of one call share a mount, for each mount is an organisation of its own.
	write := func(t *testing.T, role string, all ...annotations.Annotation) error {
		e := mount(t, role)
		var v annotations.Annotations
		kerneltest.Mount(e.Root, kernel.Define(kernel.Plugin{ID: "test/writer", Inject: []kernel.Dep{kernel.Need(annotations.Key)}, Apply: func(c *kernel.Context, _ any) error {
			v = annotations.Key.Of(c)
			return nil
		}}))
		for _, a := range all {
			if _, err := v.Write(tenantsfake.As(t.Context(), "acme"), a); err != nil {
				return err
			}
		}
		return nil
	}
	// The dashboards ask for aiops and the kind, and for both at once: each query finds the mark of its kind by
	// its text and no other. The server finds nothing by a tag that stands beside another one of its key, which
	// the stand-in of the plugin has from here.
	t.Run("the queries of the dashboards", func(t *testing.T) {
		if err := write(t, "Editor",
			annotations.Annotation{Key: "change:c", At: time.Now(), Text: "the change", Tags: []string{"change"}},
			annotations.Annotation{Key: "opened:i-1", At: time.Now(), Text: "the incident", Tags: []string{"incident", "id:i-1"}},
			// No kind, which the definition lets a mark be written with: of the two tags asked for, it has aiops alone.
			annotations.Annotation{Key: "resolved:i-2", At: time.Now(), Text: "the third"}); err != nil {
			t.Fatal(err)
		}
		for query, text := range map[string]string{"tags=aiops&tags=change": "the change", "tags=aiops&tags=incident": "the incident"} {
			var found []struct {
				ID   int64
				Text string
			}
			s.call(http.MethodGet, "/api/annotations?"+query, orgOf["acme"], nil, &found)
			if len(found) != 1 || found[0].Text != text {
				t.Errorf("%s finds %+v, want the one whose text is %q", query, found, text)
			}
		}
	})
	t.Run("a viewer", func(t *testing.T) {
		err := write(t, "Viewer", annotations.Annotation{Key: "change:c", At: time.Now(), Text: "x"})
		if err == nil || !strings.Contains(err.Error(), "refuses the token of the secret annotation-token") {
			t.Errorf("a Viewer writes an annotation: %v", err)
		}
	})
}
