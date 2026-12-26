// SPDX-License-Identifier: Apache-2.0

package entity

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
)

// The rows of the table of 07-c4-plugin-sdk.md §4.6, each kind of the parts tables of
// 04-c3-agent-fleet-gateway.md §2.8 and 09-c3-estate-and-troubleshooting.md §2.1.
func TestParsePrintsWhatItRead(t *testing.T) {
	for _, tc := range []struct {
		in      string
		kind    Kind
		parts   []string
		keyOnly bool
	}{
		{"service:prod/shop/cart", Service, []string{"prod", "shop", "cart"}, false},
		{"service:/shop/cart", Service, []string{"", "shop", "cart"}, false}, // neither env nor cluster
		{"host:agent/7f3c", Host, []string{"agent", "7f3c"}, false},
		{"host:k8s/prod-east/node-1", Host, []string{"k8s", "prod-east", "node-1"}, false},
		{"host:ext/db01", Host, []string{"ext", "db01"}, false},
		{"host:ext/db01:9100", Host, []string{"ext", "db01:9100"}, false}, // the kind ends at the first colon
		{"host:ext/DB01", Host, []string{"ext", "DB01"}, false},           // no case folding
		{"host:ext/%20db01", Host, []string{"ext", " db01"}, false},       // no trimming
		{"cluster:prod-east", Cluster, []string{"prod-east"}, false},
		{"namespace:prod-east/shop", Namespace, []string{"prod-east", "shop"}, false},
		{"workload:prod-east/shop/Deployment/cart", Workload, []string{"prod-east", "shop", "Deployment", "cart"}, false},
		{"datastore:acme-db/db.shop.internal", Datastore, []string{"acme-db", "db.shop.internal"}, false},
		{"datastore:orders", Datastore, []string{"orders"}, false},
		{"device:sw-1", Device, []string{"sw-1"}, false},
		{"unmapped:9f2c", Unmapped, []string{"9f2c"}, true},
		{"control:AC-2", Control, []string{"AC-2"}, true},
		{"storm:unmapped", Storm, []string{"unmapped"}, true},
	} {
		r, err := Parse(tc.in)
		if err != nil {
			t.Errorf("Parse(%q) = %v", tc.in, err)
			continue
		}
		if r.String() != tc.in || r.Kind() != tc.kind || !slices.Equal(r.Parts(), tc.parts) || r.KeyOnly() != tc.keyOnly {
			t.Errorf("Parse(%q) = %q of kind %q with parts %q, key only %v", tc.in, r, r.Kind(), r.Parts(), r.KeyOnly())
		}
		if n, err := New(tc.kind, tc.parts...); n != r {
			t.Errorf("New(%q, %q) = %q, %v", tc.kind, tc.parts, n, err)
		}
	}
}

func TestParseRefuses(t *testing.T) {
	for _, in := range []string{
		"host:vm/x", "host:agent/a/b", "host:k8s/prod", "host:agent", "host:", // host forms
		"Host:agent/7f3c", "host:ext/a%2fb", "host:ext/a%62", "host:ext/a b", "host:ext/a%2", // canonical only
		"pod:prod/shop/web-1", ":x", "service", "", // closed kinds
		"service:shop/cart", "service:a/b/c/d", "cluster:a/b", "namespace:shop", "workload:c/n/cart", // counts
		"datastore:a/b/c", "device:a/b", "unmapped:a/b", "control:a/b", "storm:a/b",
		"cluster:", "service:prod/shop/", "service://", "host:ext/", "datastore:/x", // empty parts
	} {
		if r, err := Parse(in); err == nil || r != (Ref{}) {
			t.Errorf("Parse(%q) = %q, %v; want a refusal", in, r, err)
		}
	}
}

// A service may ship no namespace, which is one more namespace and none of the named ones
// (ADR-025 decision 3). Its name is never empty.
func TestAServiceMayHaveNoNamespace(t *testing.T) {
	for in, parts := range map[string][]string{"service:prod//cart": {"prod", "", "cart"}, "service://cart": {"", "", "cart"}} {
		r, err := New(Service, parts...)
		if err != nil || r.String() != in || !slices.Equal(r.Parts(), parts) {
			t.Errorf("New(%q) = %q with parts %q, %v; want %q", parts, r, r.Parts(), err, in)
		}
		if got, err := Parse(in); err != nil || got != r {
			t.Errorf("Parse(%q) = %q, %v", in, got, err)
		}
	}
}

func TestNewEscapesEachPart(t *testing.T) {
	r, err := New(Host, "ext", "rack 4/u12")
	if err != nil || r.String() != "host:ext/rack%204%2Fu12" || !slices.Equal(r.Parts(), []string{"ext", "rack 4/u12"}) {
		t.Errorf("New = %q with parts %q, %v", r, r.Parts(), err)
	}
	if r, err := New(Host); err == nil {
		t.Errorf("a host with no part = %q", r)
	}
}

// A stored key never changes its form, so a kind is added here only with ADR-025.
func TestDefaultPartsTableIsClosed(t *testing.T) {
	want := []Kind{Cluster, Control, Datastore, Device, Host, Namespace, Service, Storm, Unmapped, Workload}
	if got := slices.Sorted(maps.Keys(counts)); !slices.Equal(got, want) {
		t.Errorf("kinds = %q, want %q", got, want)
	}
}

func TestHostForms(t *testing.T) {
	if got := HostForms(); !slices.Equal(got, []string{"agent", "ext", "k8s"}) {
		t.Errorf("HostForms = %v", got)
	}
}

func TestTextForm(t *testing.T) {
	type message struct {
		Target Ref `json:"target,omitzero"`
	}
	r, err := New(Service, "prod", "shop", "cart")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		m    message
		text string
	}{{message{r}, `{"target":"service:prod/shop/cart"}`}, {message{}, `{}`}} {
		b, err := json.Marshal(tc.m)
		if err != nil || string(b) != tc.text {
			t.Fatalf("Marshal = %s, %v; want %s", b, err, tc.text)
		}
		var got message
		if err := json.Unmarshal(b, &got); err != nil || got != tc.m {
			t.Errorf("Unmarshal(%s) = %+v, %v", b, got, err)
		}
	}
	if b, err := json.Marshal([]Ref{{}}); err == nil {
		t.Errorf("no reference was written as %s", b)
	}
	kept := r
	if err := json.Unmarshal([]byte(`"pod:x"`), &kept); err == nil || kept != r {
		t.Errorf("a refused text left %q, %v", kept, err)
	}
	if z := (Ref{}); z.String() != "" || z.Kind() != "" || z.Parts() != nil || z.KeyOnly() {
		t.Errorf("the zero value = %q of kind %q, parts %q", z, z.Kind(), z.Parts())
	}
}

func FuzzParseOfNew(f *testing.F) {
	f.Add("host", "ext", "rack 4/u12", "", "", 2)
	f.Add("service", "prod", "shop", "check:out%2f", "", 3)
	f.Add("workload", "c", "n", "Deployment", "\x00\xff", 4)
	f.Add("cluster", "..", "", "", "", 1)
	f.Fuzz(func(t *testing.T, kind, a, b, c, d string, n int) {
		parts := []string{a, b, c, d}[:max(0, min(n, 4))]
		r, err := New(Kind(kind), parts...)
		if err != nil {
			return
		}
		got, err := Parse(r.String())
		if err != nil || got != r || got.Kind() != Kind(kind) || !slices.Equal(got.Parts(), parts) {
			t.Errorf("New(%q, %q) = %q, and Parse of it = %q with parts %q, %v", kind, parts, r, got, got.Parts(), err)
		}
	})
}

// A reference is a key of stores, and the longest one has to fit an index of each: labels of any length come
// with an alert.
func TestAReferenceIsBounded(t *testing.T) {
	fits := strings.Repeat("a", 1024-len("unmapped:"))
	if r, err := New(Unmapped, fits); err != nil || len(r.String()) != 1024 {
		t.Errorf("a reference of 1024 bytes: %v", err)
	}
	for _, id := range []string{fits + "a", strings.Repeat("服", 300)} { // three bytes, each written as three
		if r, err := New(Unmapped, id); err == nil || len(err.Error()) > 300 {
			t.Errorf("a reference of %d bytes is taken, or the refusal %.300v repeats it", len(r.String()), err)
		}
	}
}

// The kind of a workload has one spelling whichever label or person gives it, so one Deployment is one key, one
// target and one candidate. A kind that a cluster does not have by itself stays as it is.
func TestTheKindOfAWorkloadHasOneSpelling(t *testing.T) {
	for in, want := range map[string]string{"deployment": "Deployment", "STATEFULSET": "StatefulSet", "Daemonset": "DaemonSet", "cronjob": "CronJob", "Deployment": "Deployment", "Rollout": "Rollout", "rollout": "rollout"} {
		r, err := New(Workload, "prod", "shop", in, "web")
		if err != nil || r.String() != "workload:prod/shop/"+want+"/web" {
			t.Errorf("New with the kind %s = %q, %v; want %s", in, r, err, want)
		}
	}
	if r, err := Parse("workload:prod/shop/deployment/web"); err == nil || !strings.Contains(err.Error(), "workload:prod/shop/Deployment/web") {
		t.Errorf("Parse = %q, %v; want a refusal that names the right one", r, err)
	}
}
