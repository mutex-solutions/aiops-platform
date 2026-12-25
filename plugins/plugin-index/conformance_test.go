// SPDX-License-Identifier: Apache-2.0

package index_test

import (
	"testing"

	row "github.com/mutex-solutions/aiops-platform/plugins/plugin-index"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	operationsfake "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/pluginindex/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The suite runs on the row itself, over the fake of operations; test/index runs it over the
// library too.
func TestConformance(t *testing.T) {
	conformance.Run(t, MountPluginindex)
}

// MountPluginindex is the mount that step 5 of plugin check looks up by its name.
func MountPluginindex(t *testing.T, xs []conformance.Listed) (*kernel.Root, *kernel.Fiber) {
	s := newSite(t)
	for _, x := range xs {
		s.ops.List(s.home, operations.Index{Name: x.Name, URL: "https://index.example/" + x.Name + ".json", KeyID: "key", IDs: x.IDs}, x.Has...)
	}
	return s.root, s.active()
}

// site is a home with the row and the fakes that it needs.
type site struct {
	t    *testing.T
	home string
	root *kernel.Root
	ops  *operationsfake.Fake
	dial *dialerfake.Fake
	row  *kernel.Fiber
}

func newSite(t *testing.T) *site {
	t.Helper()
	s := &site{t: t, home: t.TempDir(), root: kerneltest.New(t)}
	launch, l := launchfake.New()
	launch.Flags = map[string]string{"home": s.home}
	ops, o := operationsfake.New()
	dial, d := dialerfake.New()
	s.ops, s.dial = ops, dial
	kerneltest.Mount(s.root, l, o, d)
	s.row = s.root.Plugin(row.Plugin, nil)
	return s
}

func (s *site) active() *kernel.Fiber {
	s.t.Helper()
	if err := s.row.Await(s.t.Context()); err != nil {
		s.t.Fatal(err)
	}
	if st, err := s.row.State(s.t.Context()); err != nil || st != kernel.Active {
		s.t.Fatalf("the row is %v, %v", st, err)
	}
	return s.row
}
