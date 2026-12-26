// SPDX-License-Identifier: Apache-2.0

package content_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	contentrow "github.com/mutex-solutions/aiops-platform/plugins/content"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/content/v0/conformance"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// commit is the one that each archive of these tests is of.
const commit = "0123456789abcdef0123456789abcdef01234567"

// stand is the row between a launcher that carries what a test says and a forge that serves the
// archives of the repositories, each at /<tenant>/<source>.tar.gz.
type stand struct {
	t       *testing.T
	root    *kernel.Root
	row     *kernel.Fiber
	dialer  *kernel.Fiber
	launch  *launchfake.Launcher
	clock   *clockfake.Clock
	tenants *tenantsfake.Fake
	secrets *secretsfake.Fake
	forge   *httptest.Server

	mu       sync.Mutex
	archives map[string][]byte
	answer   http.HandlerFunc // in place of the archives, nil for none
	asked    []string         // the path and the Authorization header of each request
	carried  map[string]launch.Carried
	sources  map[string][]map[string]any
}

func newStand(t *testing.T, cfg map[string]any, serve func(http.Handler) *httptest.Server) *stand {
	t.Helper()
	s := &stand{t: t, archives: map[string][]byte{}, carried: map[string]launch.Carried{}, sources: map[string][]map[string]any{}}
	s.forge = serve(http.HandlerFunc(s.serve))
	t.Cleanup(s.forge.Close)
	var lp, cp, tp, dp, sp kernel.Plugin
	s.launch, lp = launchfake.New()
	s.clock, cp = clockfake.New()
	s.tenants, tp = tenantsfake.New()
	_, dp = dialerfake.New()
	s.secrets, sp = secretsfake.New()
	s.secrets.Modules(func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{Scope: contentrow.ID}, true
	})
	s.root = kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) {
		c.Providers = maps.Clone(c.Providers)
		if c.Providers == nil {
			c.Providers = kernel.Bindings{}
		}
		for _, k := range lp.Provides {
			c.Providers[k] = []kernel.Plugin{lp}
		}
	}))
	for _, p := range []kernel.Plugin{lp, cp, tp, sp} {
		s.root.Plugin(p, nil)
	}
	s.dialer = s.root.Plugin(dp, nil)
	s.row = s.root.Plugin(contentrow.Plugin, cfg)
	if err := s.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *stand) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.asked = append(s.asked, strings.TrimSpace(r.URL.Path+" "+r.Header.Get("Authorization")))
	data, ok := s.archives[r.URL.Path]
	answer := s.answer
	s.mu.Unlock()
	switch {
	case answer != nil:
		answer(w, r)
	case !ok:
		http.NotFound(w, r)
	default:
		_, _ = w.Write(data)
	}
}

func (s *stand) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.asked)
}

func (s *stand) answers(h http.HandlerFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answer = h
}

// carry has a bundle or a pack carry the files.
func (s *stand) carry(owner string, files map[string]string, err error) {
	x := launch.Carried{Owner: owner, Files: map[string][]byte{}, Err: err}
	for name, text := range files {
		x.Files[name] = []byte(text)
	}
	s.carried[owner] = x
	var all []launch.Carried
	for _, o := range slices.Sorted(maps.Keys(s.carried)) {
		all = append(all, s.carried[o])
	}
	s.launch.Carry(all...)
}

// push writes the archive of the source of the tenant, as a forge makes it, and adds the source to the
// config of the tenant with the fields of with.
func (s *stand) push(tenant, source string, files map[string]string, with map[string]any) {
	at := "/" + tenant + "/" + source + ".tar.gz"
	s.mu.Lock()
	s.archives[at] = archive(s.t, source+"-main/", files)
	s.mu.Unlock()
	x := map[string]any{"name": source, "archive": s.forge.URL + at, "pages": "https://git.example.com/" + tenant + "/" + source + "/src/branch/main/"}
	maps.Copy(x, with)
	s.sources[tenant] = append(slices.DeleteFunc(s.sources[tenant], func(o map[string]any) bool { return o["name"] == source }), x)
	b, err := json.Marshal(map[string]any{"sources": s.sources[tenant]})
	if err != nil {
		s.t.Fatal(err)
	}
	s.tenants.Config("", tenant, string(b))
}

// archive is what git archive writes, under the prefix.
func archive(t *testing.T, prefix string, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	head := func(h *tar.Header) {
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
	}
	head(&tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header", PAXRecords: map[string]string{"comment": commit}})
	if prefix != "" {
		head(&tar.Header{Typeflag: tar.TypeDir, Name: prefix, Mode: 0o755})
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		head(&tar.Header{Typeflag: tar.TypeReg, Name: prefix + name, Mode: 0o644, Size: int64(len(files[name])), ModTime: time.Unix(1, 0)})
		if _, err := w.Write([]byte(files[name])); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// text is x in the form of a runbook, or as it is.
func text(x conformance.File) string {
	if x.Title == "" {
		return x.Text
	}
	out := "# " + x.Title + "\n\n" + x.Text + "\n"
	if len(x.Match) > 0 {
		b, _ := json.Marshal(x.Match) // which YAML reads
		out = fmt.Sprintf("---\nowner: ops\nmatch: %s\n---\n%s", b, out)
	}
	return out
}

// The suite of content runs on the row.
func TestConformance(t *testing.T) { conformance.Run(t, MountContent) }

// MountContent is the mount that step 5 of plugin check looks up by its name.
func MountContent(t *testing.T) *conformance.Env {
	s := newStand(t, nil, httptest.NewServer)
	return &conformance.Env{Root: s.root, Provider: s.row, Down: func(string) {
		s.answers(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	}, Carry: func(tenant, owner string, files ...conformance.File) {
		of := map[string]string{}
		for _, x := range files {
			of[x.Path] = text(x)
		}
		if tenant == "" {
			s.carry(owner, of, nil)
		} else {
			s.push(tenant, owner, of, nil)
		}
	}}
}
