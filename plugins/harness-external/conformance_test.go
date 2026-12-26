// SPDX-License-Identifier: Apache-2.0

package harnessexternal_test

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/internal/harnessreplay"
	external "github.com/mutex-solutions/aiops-platform/plugins/harness-external"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/conformance"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	sidecarsfake "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	treesfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "write the cassettes of the suite again, from the process in memory")

const suiteNote = "The exchanges of the suite of harnesses with the process in memory of internal/harnessreplay: go test ./plugins/harness-external -run Records -update writes them. No output of the upstream is in it."

// suiteFile is the cassette of the suite for a value of tools.
func suiteFile(tools string) string { return "testdata/suite-" + tools + ".cassette.jsonl" }

// site is the row beside its process, on a root that has no dispatcher yet.
type site struct {
	*testing.T
	root     *kernel.Root
	fiber    *kernel.Fiber
	process  *harnessreplay.Process
	sidecars *sidecarsfake.Sidecars
	reg      harnesses.Registry
}

const attempt = "0123456789abcdef0123456789abcdef"

// newSite mounts the row with cfg for a process that change may have altered before.
func newSite(t *testing.T, cfg map[string]any, change ...func(*harnessreplay.Process)) *site {
	t.Helper()
	s := &site{T: t, root: kerneltest.New(t)}
	leased := func(key, run string) (*harnesses.Views, error) {
		if s.reg == nil {
			return nil, harnesses.ErrEnded
		}
		return s.reg.Leased(tenantsfake.As(context.Background(), strings.TrimPrefix(key, "key-of-")), external.Instance, run)
	}
	entries := map[string]harnessreplay.Entry{}
	for _, tenant := range []string{"acme", "globex"} {
		entries["aiops-"+tenant+"-standard"] = harnessreplay.Entry{Tier: "standard", Key: "key-of-" + tenant}
	}
	s.process = harnessreplay.New(t, harnessreplay.Surface(t, leased), entries)
	if cfg["tools"] == external.Facade {
		s.process.Facade(leased)
	}
	for _, c := range change {
		c(s.process)
	}
	var beside kernel.Plugin
	s.sidecars, beside = sidecarsfake.New()
	s.sidecars.Recheck = func() { _ = s.root.Notify(context.Background(), sidecars.Key) }
	s.sidecars.Set(external.Instance, s.process.Address(), attempt)
	_, views := treesfake.NewBound(external.Plugin)
	kerneltest.Mount(s.root, beside, views)
	s.fiber = s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: external.Name}).Plugin(external.Plugin, cfg)
	return s
}

// reads has the site know the registry once there is one, and at its return where it is there already.
func (s *site) reads() *site {
	_ = s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(harnesses.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.reg = harnesses.Key.Of(c); return nil }}), nil).Await(s.Context()) // which ends too while it waits for the key
	return s
}

// caseOf is the case of the suite that a mount is for. The first mount comes before the first case.
func caseOf(t testing.TB) string {
	if _, name, sub := strings.Cut(t.Name(), "/"); sub {
		return name[strings.LastIndex(name, "/")+1:]
	}
	return "describe"
}

// The suite of the definition runs on the row against the cassettes, for both ways to the tools: each
// request is the recorded one.
func TestConformance(t *testing.T) { conformance.Run(t, MountHarnesses) }

func TestConformanceByTheFacade(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) { return replayed(t, external.Facade) })
}

// MountHarnesses is the mount that step 5 of plugin check looks up by its name.
func MountHarnesses(t *testing.T) (conformance.Subject, *kernel.Root) {
	return replayed(t, external.InRequest)
}

func replayed(t *testing.T, tools string) (conformance.Subject, *kernel.Root) {
	s := newSite(t, map[string]any{"tools": tools}).reads()
	// How often a slow model is asked before the wrap-up is a matter of time, which no cassette has.
	if name := caseOf(t); name != "wrap-up" {
		s.process.Replay(harnessreplay.Load(t, suiteFile(tools)), name)
	}
	return conformance.Contribution(s.fiber), s.root
}

// The same suite runs on the process in memory, and what is said there is the cassette, line by line.
func TestTheProcessRecordsTheSuite(t *testing.T) {
	for _, tools := range []string{external.InRequest, external.Facade} {
		t.Run(tools, func(t *testing.T) {
			var lines []string
			conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
				s, name := newSite(t, map[string]any{"tools": tools}).reads(), caseOf(t)
				if name == tools {
					name = "describe"
				}
				s.process.Record(func(x harnessreplay.Exchange) {
					if x.Case = name; name == "wrap-up" {
						return
					}
					if name == "cancel" && x.Side == "chat" { // it learns before the end of its model that the client left, or after it
						x.Response, x.Ended = json.RawMessage(`""`), true
					}
					b, err := json.Marshal(x)
					if err != nil {
						t.Error(err)
					}
					lines = append(lines, string(b))
				})
				return conformance.Contribution(s.fiber), s.root
			})
			if t.Failed() {
				return
			}
			got := harnessreplay.Header(suiteNote) + "\n" + strings.Join(lines, "\n") + "\n"
			if *update {
				if err := os.WriteFile(suiteFile(tools), []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			held, err := os.ReadFile(suiteFile(tools))
			if err != nil || sorted(string(held)) != sorted(got) {
				t.Errorf("%s is not what the suite says to the process, %v: write it again with -update and read the difference, which begins at\n%s", suiteFile(tools), err, differs(sorted(string(held)), sorted(got)))
			}
		})
	}
}

// differs is the first line of b that a does not have in its place.
func differs(a, b string) string {
	was := strings.Split(a, "\n")
	for i, line := range strings.Split(b, "\n") {
		if i >= len(was) || was[i] != line {
			return line
		}
	}
	return "its end"
}

// sorted is a cassette without the order of the runs of two tenants at once.
func sorted(tape string) string {
	of := map[string][]string{}
	var names []string
	for line := range strings.Lines(tape) {
		var x harnessreplay.Exchange
		_ = json.Unmarshal([]byte(line), &x)
		at := x.Case + " " + x.Entry
		if of[at] == nil {
			names = append(names, at)
		}
		of[at] = append(of[at], line)
	}
	slices.Sort(names)
	var b strings.Builder
	for _, n := range names {
		b.WriteString(strings.Join(of[n], ""))
	}
	return b.String()
}
