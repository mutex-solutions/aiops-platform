// SPDX-License-Identifier: Apache-2.0

package toolsmcpfacade_test

import (
	"slices"
	"strings"
	"testing"

	facade "github.com/mutex-solutions/aiops-platform/plugins/tools-mcp-facade"
	"github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/conformance"
	harnessesfake "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/fake"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The tools are at one route of the internal listener, which no public route reaches.
func TestTheRouteIsOfTheInternalListener(t *testing.T) {
	root := kerneltest.New(t)
	conformance.Around(t, root)
	routes, httpRow := httpfake.New()
	_, dispatcher := harnessesfake.NewOnSite()
	kerneltest.Mount(root, httpRow, dispatcher)
	if err := root.Plugin(facade.Plugin, nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := routes.Inventory(); len(got) != 1 || !strings.Contains(got[0], "internal") || !slices.ContainsFunc(got, func(r string) bool { return strings.HasSuffix(r, "POST /v1/tools") }) {
		t.Errorf("the row has the routes %q", got)
	}
}
