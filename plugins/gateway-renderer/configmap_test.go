// SPDX-License-Identifier: Apache-2.0

package gatewayrenderer_test

import (
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// cluster is the API server of a cluster with one ConfigMap, which holds a write to the resource
// version that it names.
type cluster struct {
	mu      sync.Mutex
	version int
	data    map[string]string
	extra   map[string]any // of the metadata, which a write keeps
	token   string
	race    func() // runs once between a read and the write after it
	writes  []string
}

func (c *cluster) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r.URL.Path != "/api/v1/namespaces/aiops/configmaps/gateway-files" || r.Header.Get("Authorization") != "Bearer "+c.token {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	object := func() any {
		m := map[string]any{"name": "gateway-files", "namespace": "aiops", "resourceVersion": fmt.Sprint(c.version)}
		for k, v := range c.extra {
			m[k] = v
		}
		return map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": m, "data": c.data}
	}
	switch r.Method {
	case http.MethodGet:
		_ = json.NewEncoder(w).Encode(object())
		if c.race != nil {
			race := c.race
			c.race = nil
			race()
		}
	case http.MethodPut:
		b, _ := io.ReadAll(r.Body)
		var in struct {
			Metadata map[string]any
			Data     map[string]string
		}
		if err := json.Unmarshal(b, &in); err != nil || in.Metadata["resourceVersion"] != fmt.Sprint(c.version) {
			c.writes = append(c.writes, "conflict")
			w.WriteHeader(http.StatusConflict)
			return
		}
		c.version++
		c.data, c.extra = in.Data, map[string]any{"labels": in.Metadata["labels"]}
		c.writes = append(c.writes, "write")
		_ = json.NewEncoder(w).Encode(object())
	}
}

func (c *cluster) file(name string) string { c.mu.Lock(); defer c.mu.Unlock(); return c.data[name] }

// On a cluster the row writes the three files into a ConfigMap, all at once and only over the one
// that it read, so an older snapshot never lands after a newer one (04-c3-agent-fleet-gateway.md
// section 3.2 gwr; 08-profiles-roadmap-adrs.md section 4.1).
func TestTheFilesGoIntoAConfigMap(t *testing.T) {
	api := &cluster{version: 7, token: "one", extra: map[string]any{"labels": map[string]any{"a": "b"}}}
	srv := httptest.NewTLSServer(api)
	t.Cleanup(srv.Close)
	account := t.TempDir()
	put := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(account, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("token", "one\n")
	put("ca.crt", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})))

	s := newSite(t)
	s.dialer.Route("example.com:443", srv.Listener.Addr().String())
	s.config["configMap"] = map[string]any{"namespace": "aiops", "name": "gateway-files", "server": "https://example.com", "account": account}
	s.again(s.names[0], s.names[1])
	s.issuer.set("k1")
	s.render()
	s.settle()
	one := s.version("k1")
	if one == "" || !strings.Contains(api.file("lds.json"), one) || api.file("cds.json") == "" || api.file("bootstrap.json") == "" {
		t.Fatalf("the ConfigMap holds %d files and no version %q", len(api.data), one)
	}
	if left, _ := os.ReadDir(s.dir); len(left) != 0 {
		t.Errorf("the directory holds %v too", left)
	}
	if api.extra["labels"].(map[string]any)["a"] != "b" {
		t.Errorf("the write left the metadata %v", api.extra)
	}
	s.render()
	s.settle()
	if !slices.Equal(api.writes, []string{"write"}) {
		t.Errorf("two renders of one snapshot made %q, want one write", api.writes)
	}

	// Somebody writes between the read and the write of the row. The account has a new token by
	// then, which the row reads for each call.
	put("token", "two")
	api.mu.Lock()
	api.token, api.race = "two", func() { api.version++ }
	api.mu.Unlock()
	s.issuer.set("k1", "k2")
	s.render()
	s.settle()
	s.minute()
	two := s.version("k2")
	if two == "" || !strings.Contains(api.file("lds.json"), two) || !slices.Equal(api.writes, []string{"write", "conflict", "write"}) {
		t.Errorf("after a write of another the ConfigMap has no version %q, with %q", two, api.writes)
	}

	// A key set that got empty keeps the files, as in a directory.
	s.issuer.set()
	s.render()
	s.settle()
	if !strings.Contains(api.file("lds.json"), two) {
		t.Error("an empty key set took the files away")
	}
}
