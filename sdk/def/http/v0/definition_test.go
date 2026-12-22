// SPDX-License-Identifier: Apache-2.0

package http_test

import (
	nethttp "net/http"
	"testing"

	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

type routes struct{}

func (routes) Handle(*kernel.Context, httpdef.Route) error { return nil }

func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{
		Keys:    []kernel.AnyKey{httpdef.Key},
		Signed:  []string{"http/request"},
		Hooks:   []deftest.Hook{deftest.Event(httpdef.Request)},
		Provide: func(c *kernel.Context) error { return httpdef.Key.Provide(c, routes{}) },
	})
}

func TestLabelNamesTheListenerAndThePattern(t *testing.T) {
	r := httpdef.Route{Listener: httpdef.Public, Pattern: "GET /v1/incidents/{id}", Handler: nethttp.NotFoundHandler()}
	if got, want := httpdef.Label(r), "http:public GET /v1/incidents/{id}"; got != want {
		t.Errorf("Label = %q, want %q", got, want)
	}
}
