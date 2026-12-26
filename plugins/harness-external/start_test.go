// SPDX-License-Identifier: Apache-2.0

package harnessexternal_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	external "github.com/mutex-solutions/aiops-platform/plugins/harness-external"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/conformance"
	harnessesfake "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/fake"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	sidecarsfake "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	treesfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// A question of a pillar that selects the harness is answered by the process that sidecars names.
func TestAProcessAnswersAQuestion(t *testing.T) {
	process := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/info" {
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "0.46.0", "models": []string{"aiops-acme-standard"}, "toolsets": []any{map[string]any{"name": "bash", "enabled": false, "status": "disabled"}}})
			return
		}
		_, _ = fmt.Fprint(w, "event: ai_answer_end\ndata: {\"analysis\": \"It was the disk.\", \"conversation_history\": []}\n\n")
	}))
	defer process.Close()
	root := kerneltest.New(t)
	beside, sidecarsPlugin := sidecarsfake.New()
	beside.Set("harness-sidecar", strings.TrimPrefix(process.URL, "http://"), "0123456789abcdef0123456789abcdef")
	_, views := treesfake.NewBound(external.Plugin)
	_, dispatcher := harnessesfake.NewOnSite()
	world := conformance.Around(t, root)
	kerneltest.Mount(root, dispatcher, sidecarsPlugin, views)
	as := tenantsfake.As(t.Context(), "acme")
	var reg harnesses.Registry
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(harnesses.Key), kernel.Need(llm.Key)}, Apply: func(c *kernel.Context, _ any) error {
		reg = harnesses.Key.Of(c)
		_, err := llm.Key.Of(c).MakeKey(as, "harness-sidecar")
		return err
	}}))
	world.Rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{{ID: "pillar-incident", Plugin: "core:group", State: kernel.Active,
		Config: map[string]any{"harness": "harness-external", "kinds": map[string]any{"ask": map[string]any{}}}}}})
	root.Context().Intercept(composition.Key, composition.RowInfo{ID: "harness-external"}).Plugin(external.Plugin, nil)
	if err := root.Settle(context.WithoutCancel(t.Context())); err != nil {
		t.Fatal(err)
	}
	r, err := reg.Dispatch(as, &harnesses.Task{Kind: harnesses.Ask, Agent: "incident", Question: "why?", Actor: conformance.Alice})
	if err != nil || r.Harness != "harness-external" || r.Answer == nil || r.Answer.Text != "It was the disk." {
		t.Fatalf("the run = %+v, %v; want the answer of the process", r, err)
	}
}
