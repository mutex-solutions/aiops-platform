// SPDX-License-Identifier: Apache-2.0

package index

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/operations"
	pluginindex "github.com/mutex-solutions/aiops-platform/plugins/plugin-index"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	indexdef "github.com/mutex-solutions/aiops-platform/sdk/def/pluginindex/v0"
	suite "github.com/mutex-solutions/aiops-platform/sdk/def/pluginindex/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// site is the kernel of a site: the operations library, the row plugin-index and a dialer that
// records what it dials.
type site struct {
	home string
	root *kernel.Root
	dial *dialerfake.Fake
	row  *kernel.Fiber
	asks *atomic.Int32 // the requests that the server of the indexes got
}

func signer() def.Caller {
	return def.Caller{Env: func(n string) (string, bool) { return "test", n == password }}
}

// library mounts the operations library on root and returns it.
func library(root *kernel.Root) (ops def.Operations) {
	kerneltest.Mount(root, operations.Plugin, kernel.Define(kernel.Plugin{ID: "aiops-test/site", Inject: []kernel.Dep{kernel.Need(def.Key)},
		Apply: func(c *kernel.Context, _ any) error { ops = def.Key.Of(c); return nil }}))
	return ops
}

// serve signs and serves the indexes xs, has trust.yaml of home name them, and returns how many
// requests the server got.
func serve(t *testing.T, ops def.Operations, home string, xs []suite.Listed) *atomic.Int32 {
	t.Helper()
	dir, asks := t.TempDir(), &atomic.Int32{}
	files := http.FileServer(http.Dir(dir))
	served := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { asks.Add(1); files.ServeHTTP(w, q) }))
	t.Cleanup(served.Close)
	for _, x := range xs {
		k, err := ops.GenerateKey(t.Context(), def.KeyRequest{Caller: signer(), Prefix: filepath.Join(dir, x.Name)})
		if err != nil {
			t.Fatal(err)
		}
		doc := filepath.Join(dir, x.Name+".json")
		put(t, dir, map[string]string{x.Name + ".json": document(t, x, string(readFile(t, k.Paths[1])))})
		if _, err := ops.SignIndex(t.Context(), def.SignIndexRequest{Caller: signer(), Document: doc, Key: k.Paths[0]}); err != nil {
			t.Fatal(err)
		}
		if _, err := ops.AddIndex(t.Context(), def.IndexRequest{Caller: signer(), Home: home, Name: x.Name, URL: served.URL + "/" + x.Name + ".json", KeyFile: k.Paths[1], IDs: x.IDs}); err != nil {
			t.Fatal(err)
		}
	}
	return asks
}

func newSite(t *testing.T, xs []suite.Listed) *site {
	t.Helper()
	s := &site{home: t.TempDir(), root: kerneltest.New(t)}
	launch, l := launchfake.New()
	launch.Flags = map[string]string{"home": s.home}
	dial, d := dialerfake.New()
	s.dial = dial
	kerneltest.Mount(s.root, l, d)
	s.asks = serve(t, library(s.root), s.home, xs)
	s.row = s.root.Plugin(pluginindex.Plugin, nil)
	if err := s.row.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st, err := s.row.State(t.Context()); err != nil || st != kernel.Active {
		t.Fatalf("the row is %v, %v", st, err)
	}
	return s
}

// document is x in the form of format 1.0.
func document(t *testing.T, x suite.Listed, key string) string {
	t.Helper()
	var plugins []any
	for _, f := range x.Has {
		if n := len(plugins); n == 0 || plugins[n-1].(entry)["id"] != f.ID {
			e := entry{"id": f.ID, "publisher": entry{"id": filepath.Dir(f.ID), "keys": []any{key}}, "title": f.Title, "description": f.Description, "versions": []any{}}
			if f.RenamedTo != "" {
				e["renamedTo"] = f.RenamedTo
			}
			plugins = append(plugins, e)
		}
		if f.Version == "" {
			continue
		}
		v := entry{"version": f.Version, "artifact": f.Spec, "manifestDigest": f.ManifestDigest, "runtimes": f.Runtimes, "license": f.License, "attestations": []any{},
			"requires": entry{"definitions": entry{}}, "compat": []any{entry{"release": f.Release, "status": f.Status, "checked": "2026-12-23T00:00:00Z"}}}
		var systems []any
		for _, sys := range f.Systems {
			systems = append(systems, entry{"system": sys, "versions": ">=1", "tested": []string{"1.0"}, "credential": "read-only"})
		}
		v["integrates"] = systems
		e := plugins[len(plugins)-1].(entry)
		e["versions"] = append(e["versions"].([]any), v)
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(entry{"indexVersion": "1.0", "name": x.Name, "serial": 1, "expires": time.Now().UTC().Truncate(time.Second).Add(time.Hour), "plugins": plugins}); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// The row passes the suite of its definition on the operations library, with documents that are
// signed and served.
func TestPluginIndexOnTheLibrary(t *testing.T) {
	t.Parallel()
	suite.Run(t, func(t *testing.T, xs []suite.Listed) (*kernel.Root, *kernel.Fiber) {
		s := newSite(t, xs)
		return s.root, s.row
	})
}

// The kernel reaches an index through its dialer alone, and once a caller asks: the row that is
// applied dials nothing, a search dials what trust.yaml names, and where the dialer refuses the
// address the server is not asked (ADR-067 decisions 4 and 14).
func TestTheKernelReadsAnIndexThroughTheDialer(t *testing.T) {
	t.Parallel()
	s := newSite(t, suite.Indexes()[:1])
	if n := len(s.dial.Calls()); n != 0 || s.asks.Load() != 0 {
		t.Errorf("the row is applied, and it dialled %d times and asked %d times", n, s.asks.Load())
	}
	var idx indexdef.Index
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/consumer", Inject: []kernel.Dep{kernel.Need(indexdef.Key)},
		Apply: func(c *kernel.Context, _ any) error { idx = indexdef.Key.Of(c); return nil }}))
	if fs, err := idx.Search(t.Context(), ""); err != nil || len(fs) == 0 {
		t.Fatalf("Search = %v, %v", fs, err)
	}
	calls := s.dial.Calls()
	if len(calls) == 0 || s.asks.Load() != 2 {
		t.Fatalf("a search dialled %v and asked %d times; want the dialer and the document with its signature", calls, s.asks.Load())
	}
	s.dial.Refuse(calls[0].Host)
	if fs, err := idx.Search(t.Context(), ""); err == nil || len(fs) != 0 || s.asks.Load() != 2 {
		t.Errorf("an address that the dialer refuses: %v, %v, asked %d times", fs, err, s.asks.Load())
	}
}
