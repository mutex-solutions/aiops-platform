// SPDX-License-Identifier: Apache-2.0

package inventory_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inventory "github.com/mutex-solutions/aiops-platform/plugins/plugin-inventory"
	health "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	metricsfake "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The series of ADR-021 decision 5: 1 for a key with an ACTIVE provider that no probe calls failed,
// 0 for one with none, and nothing for a key whose provider another role runs.
func TestEachWatchedKeyHasItsSeries(t *testing.T) {
	s := newSite(t)
	series, plugin := metricsfake.New()
	kerneltest.Mount(s.root, plugin)
	s.launch.RoleName = "api"
	s.launch.Modules = []launch.CatalogEntry{{ID: "test/store", Provides: []string{"cache"}}, {ID: "test/away", Provides: []string{"queue"}}, {ID: "test/off", Provides: []string{"pages"}}}
	var status atomic.Value
	status.Store(health.OK)
	p := store("test/store")
	p.Inject = []kernel.Dep{kernel.Want(health.Key)}
	apply := p.Apply
	p.Apply = func(c *kernel.Context, cfg any) error {
		health.For(c).Probe("store", func(context.Context) (health.Status, string) { return status.Load().(health.Status), "" })
		return apply(c, cfg)
	}
	provider := s.add(launch.Row{ID: "store", Plugin: "test/store", Enabled: true, Roles: []string{"api", "worker"}}, "", p)
	s.add(launch.Row{ID: "away", Plugin: "test/away", Enabled: true, Roles: []string{"worker"}}, "", kernel.Plugin{})
	s.add(launch.Row{ID: "off", Plugin: "test/off", Roles: []string{"api"}}, "", kernel.Plugin{})
	s.settle(t)
	f := s.root.Plugin(inventory.Plugin, map[string]any{"keys": []any{"cache", "queue", "pages", "nobody"}, "every": "10ms"})
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	reads := func(want ...string) {
		t.Helper()
		var got []string
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			got = nil
			for _, x := range series.Series() {
				if x.Name == "aiops_inventory_key_up" {
					got = append(got, fmt.Sprintf("%s %v", x.Labels[len(x.Labels)-1].Value, x.Value))
				}
			}
			slices.Sort(got)
			if slices.Equal(got, want) {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("the series are %q, want %q", got, want)
			}
		}
	}
	reads("cache 1", "nobody 0", "pages 0")
	status.Store(health.Failed)
	reads("cache 0", "nobody 0", "pages 0")
	status.Store(health.Degraded)
	reads("cache 1", "nobody 0", "pages 0")
	if err := provider.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.settle(t)
	reads("cache 0", "nobody 0", "pages 0")
	if err := f.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	reads()
}

// With the word none the operator said that nobody hears of a dead kernel, and each boot says it
// back (ADR-021 decision 8).
func TestNoReceiverIsSaidAtTheStart(t *testing.T) {
	for word, said := range map[string]bool{"none": true, "": false} {
		var out bytes.Buffer
		s := newSite(t, kerneltest.WithConfig(func(k *kernel.Config) { k.LogHandler = slog.NewTextHandler(&out, nil) }))
		f := s.root.Plugin(inventory.Plugin, map[string]any{"platformHealth": word})
		if err := f.Await(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(out.String(), "NOBODY HEARS that the kernel is dead"); got != said {
			t.Errorf("with the receiver %q the log says %q", word, out.String())
		}
	}
}

func TestTheConfigOfTheKeysIsChecked(t *testing.T) {
	for name, c := range map[string]struct {
		raw map[string]any
		bad bool
	}{
		"none":             {nil, false},
		"keys":             {map[string]any{"keys": []any{"http", "sql"}, "platformHealth": "none"}, false},
		"a key twice":      {map[string]any{"keys": []any{"http", "http"}}, true},
		"a key of no name": {map[string]any{"keys": []any{""}}, true},
		"another word":     {map[string]any{"platformHealth": "https://pager.example.org"}, true},
		"no pause":         {map[string]any{"every": "0s"}, true},
	} {
		if _, err := inventory.Plugin.Decode(c.raw); (err != nil) != c.bad {
			t.Errorf("%s: %v", name, err)
		}
	}
}
