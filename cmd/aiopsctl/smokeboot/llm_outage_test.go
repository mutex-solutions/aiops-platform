// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mutex-solutions/aiops-platform/plugins/clock"
	llmprovider "github.com/mutex-solutions/aiops-platform/plugins/llm-provider-openai-compatible"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// TestLLMGatewayOutageOnDSN: an outage of the model, or a wrong key, leaves the day of the tenant
// as it is, since nobody bills for what no model took. The provider is the real one. A request that
// a model may have worked on costs its highest price, however the call ended.
func TestLLMGatewayOutageOnDSN(t *testing.T) {
	needDSN(t)
	BesideOthers(t)
	untrusted := httptest.NewUnstartedServer(nil)
	untrusted.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, 0)
	untrusted.StartTLS()
	defer untrusted.Close()
	says := func(status int) string {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "/elsewhere")
			w.WriteHeader(status)
		}))
		t.Cleanup(s.Close)
		return s.URL
	}
	breaks := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	defer breaks.Close()
	// The model has thought for a while, and says how long, when the credit of the account ends.
	ends := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "data: {\"model\":\"m\",\"choices\":[{\"delta\":{\"reasoning_content\":\"hm\"}}]}\n\n",
			"data: {\"model\":\"m\",\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":900}}\n\n",
			"data: {\"error\":{\"message\":\"no credit\",\"code\":402}}\n\n")
	}))
	defer ends.Close()
	p := newLLMSite(t, llm.USD, clock.Plugin, "openai-compatible")
	_, dials := dialerfake.New()
	kerneltest.Mount(p.root, dials)
	paid := int64(0)
	for name, c := range map[string]struct {
		url   string
		costs bool
	}{
		"nobody listens":                    {url: "http://127.0.0.1:1"},
		"a certificate that nobody trusts":  {url: untrusted.URL},
		"no key where one is asked for":     {url: says(http.StatusUnauthorized)},
		"a key that may not do it":          {url: says(http.StatusForbidden)},
		"an account with nothing on it":     {url: says(http.StatusPaymentRequired)},
		"a redirect":                        {url: says(http.StatusTemporaryRedirect)},
		"an upstream that fails":            {url: says(http.StatusInternalServerError), costs: true},
		"a proxy with no answer in time":    {url: says(http.StatusGatewayTimeout), costs: true},
		"a line that breaks before a chunk": {url: breaks.URL, costs: true},
		"an account that ends in an answer": {url: ends.URL, costs: true},
	} {
		p.mu.Lock()
		p.mounting = moduleOf(t, llmprovider.Plugin)
		p.mu.Unlock()
		// A row of its own for each, which has a breaker of its own.
		f := p.root.Context().Intercept(composition.Key, composition.RowInfo{ID: name}).Plugin(llmprovider.Plugin, map[string]any{"baseURL": c.url})
		if err := f.Await(t.Context()); err != nil {
			t.Fatal(err)
		}
		v, opened := p.opened(name), false
		for range 20 {
			err := p.stream(v, llmAsk("why", true))
			if err == nil {
				t.Fatalf("%s: the call passed", name)
			}
			opened = opened || errors.Is(err, guard.ErrOpen)
		}
		if !opened {
			t.Errorf("%s: the breaker stays closed, as if the failures were none of the model", name)
		}
		got, err := v.Close(tenantsfake.As(t.Context(), "acme"))
		if err != nil || got.Requests < 5 || (got.MicroUSD > 0) != c.costs {
			t.Errorf("%s: Close = %+v, %v; want five requests or more, and a cost: %t", name, got, err, c.costs)
		}
		if err := errors.Join(f.Dispose(t.Context()), f.Await(t.Context())); err != nil {
			t.Fatal(err)
		}
		paid += got.MicroUSD
		if held, cost, flying := p.llmDay(); held != paid || cost != paid || flying != 0 {
			t.Errorf("%s: the day is charged with %d and its calls cost %d with %d in flight; want %d", name, held, cost, flying, paid)
		}
	}
}
