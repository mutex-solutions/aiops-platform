// SPDX-License-Identifier: Apache-2.0

package index_test

import (
	"context"
	"errors"
	"net"
	"reflect"
	"slices"
	"strings"
	"testing"

	row "github.com/mutex-solutions/aiops-platform/plugins/plugin-index"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginindex "github.com/mutex-solutions/aiops-platform/sdk/def/pluginindex/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// consume returns the pluginIndex that a consumer on root reads.
func consume(t testing.TB, root *kernel.Root) pluginindex.Index {
	t.Helper()
	var idx pluginindex.Index
	f := root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops/consumer", Inject: []kernel.Dep{kernel.Need(pluginindex.Key)},
		Apply: func(c *kernel.Context, _ any) error { idx = pluginindex.Key.Of(c); return nil }}), nil)
	if err := f.Await(t.Context()); err != nil || idx == nil {
		t.Fatalf("no pluginIndex: %v", err)
	}
	return idx
}

// The kernel contacts an index only on an operator's command (07-c4-plugin-sdk.md section 9): the
// row, applied for a site that names an index, asked nothing of the library and dialled nothing.
func TestApplyContactsNothing(t *testing.T) {
	s := newSite(t)
	s.ops.List(s.home, operations.Index{Name: "project", URL: "https://index.example/project.json", KeyID: "key", IDs: []string{"acme/*"}})
	s.active()
	idx := consume(t, s.root)
	if calls, dials := s.ops.Calls(), s.dial.Calls(); len(calls) != 0 || len(dials) != 0 {
		t.Errorf("Apply called %v of the library and dialled %v; want neither", calls, dials)
	}
	if _, err := idx.Search(t.Context(), ""); err != nil || !slices.Equal(s.ops.Calls(), []string{"Search"}) {
		t.Errorf("Search: %v, and the library was called for %v", err, s.ops.Calls())
	}
}

// A site that names no index is told so, by an error that names the command that adds one.
func TestNoIndexIsNamed(t *testing.T) {
	s := newSite(t)
	s.active()
	if fs, err := consume(t, s.root).Search(t.Context(), "x"); !errors.Is(err, pluginindex.ErrNoIndex) || len(fs) != 0 {
		t.Errorf("Search = %v, %v; want ErrNoIndex", fs, err)
	}
}

// The row serves without a dialer, as in a profile that composes none, and then reaches no index: a
// dial is refused, and says why. It takes the dialer once one is mounted.
func TestWithNoDialerNoIndexIsReached(t *testing.T) {
	root, rec := kerneltest.New(t), &recorder{}
	launch, l := launchfake.New()
	launch.Flags = map[string]string{"home": "/srv/site"}
	kerneltest.Mount(root, l, rec.plugin(), row.Plugin)
	_, _ = consume(t, root).Search(t.Context(), "")
	if _, err := rec.search.Dial(t.Context(), "tcp", "index.example:443"); !errors.Is(err, operations.ErrRefused) || !strings.Contains(err.Error(), "no dialer") {
		t.Errorf("a dial with no dialer: %v; want ErrRefused that names it", err)
	}
	dial, d := dialerfake.New()
	dial.Refuse("index.example:443")
	kerneltest.Mount(root, d)
	if _, err := rec.search.Dial(t.Context(), "tcp", "index.example:443"); err == nil || len(dial.Calls()) != 1 {
		t.Errorf("a dial once there is a dialer: %v, and it was asked %d times", err, len(dial.Calls()))
	}
}

// recorder is an operations that records what it was asked.
type recorder struct {
	operations.Operations
	search  operations.SearchRequest
	resolve operations.SpecRequest
}

func (r *recorder) plugin() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "aiops/operations", Provides: []kernel.AnyKey{operations.Key},
		Apply: func(c *kernel.Context, _ any) error { return operations.Key.Provide(c, r) }})
}

func (r *recorder) Search(_ context.Context, q operations.SearchRequest) ([]operations.Found, error) {
	r.search = q
	return nil, nil
}

func (r *recorder) Resolve(_ context.Context, q operations.SpecRequest) (operations.Found, error) {
	r.resolve = q
	return operations.Found{}, nil
}

// The library is asked for the home and trust file of the process, and is handed the dialer and no
// environment, in which a registry credential would be (ADR-067 decision 4).
func TestTheLibraryDialsThroughTheDialer(t *testing.T) {
	root, rec := kerneltest.New(t), &recorder{}
	launch, l := launchfake.New()
	const trust = "/etc/aiops/trust.yaml"
	launch.Flags = map[string]string{"home": "/srv/site", "trust": trust}
	dial, d := dialerfake.New()
	dial.Refuse("index.example:443")
	kerneltest.Mount(root, l, d, rec.plugin(), row.Plugin)
	idx := consume(t, root)
	_, _ = idx.Search(t.Context(), "logs")
	_, _ = idx.Resolve(t.Context(), "acme/logs", "0.1.0", "project")
	_, _ = idx.Resolve(t.Context(), "acme/logs", "", "")
	search, resolve := rec.search, rec.resolve
	for _, c := range []operations.Caller{search.Caller, resolve.Caller} {
		if c.Env != nil || c.Dial == nil || c.Trust != trust {
			t.Fatalf("the caller %+v; want trust %q, the dialer and no environment", c, trust)
		}
		var conn net.Conn
		if conn, _ = c.Dial(t.Context(), "tcp", "index.example:443"); conn != nil {
			t.Error("the dial that the dialer refuses gave a connection")
		}
	}
	if calls := dial.Calls(); len(calls) != 2 || calls[0].Host != "index.example:443" {
		t.Errorf("the dialer was asked for %v", calls)
	}
	search.Caller, resolve.Caller = operations.Caller{}, operations.Caller{}
	if want := (operations.SearchRequest{Home: "/srv/site", Query: "logs"}); !reflect.DeepEqual(search, want) {
		t.Errorf("Search was asked %+v; want %+v", search, want)
	}
	if want := (operations.SpecRequest{Home: "/srv/site", Spec: "acme/logs"}); !reflect.DeepEqual(resolve, want) {
		t.Errorf("Resolve was asked %+v; want %+v", resolve, want)
	}
}
