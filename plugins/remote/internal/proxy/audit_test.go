// SPDX-License-Identifier: Apache-2.0

package proxy_test

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// texts is a message with the fields of, in the order of their numbers from 1.
func texts(of ...string) (b []byte) {
	for i, s := range of {
		b = protowire.AppendString(protowire.AppendTag(b, protowire.Number(i+1), protowire.BytesType), s)
	}
	return b
}

// audits sends the callback method of audit with payload, and returns the refusal, or "".
func (p *peer) audits(method string, payload []byte) string {
	st := p.result(&remotev0.PluginFrame{Message: &remotev0.PluginFrame_Callback{Callback: &remotev0.Callback{Activation: p.open.Activation,
		Definition: "audit@0.1", Method: method, Payload: payload, TimeoutMs: 5000}}})
	if st.GetCode() == 0 && st != nil {
		return ""
	}
	return reason(st) + " " + st.GetMessage()
}

// An instance whose manifest uses audit appends to the chain of the tenant of its connection, each
// record in a commit of its own (00-decisions.md section 4.1; ADR-041 decision 13). The provider
// writes the row and the plugin: the request has no field for them or for a tenant, and one that
// writes more fields than the wire form has says nothing with them. No other method of audit is a
// callback, so remote code reads no chain, and a record that the definition refuses is refused.
func TestARemotePluginAppendsToTheChainOfItsTenant(t *testing.T) {
	w := newWorld(t)
	chains, ap := auditfake.New()
	w.want(w.root.Plugin(ap, nil), kernel.Active)
	record := texts("https://issuer.example.com#alice", "acme.synced", "job-7")
	detail := protowire.AppendBytes(protowire.AppendTag(record, 4, protowire.BytesType), texts("count", "3"))
	forged := detail
	for n := protowire.Number(5); n < 9; n++ {
		forged = protowire.AppendString(protowire.AppendTag(slices.Clip(forged), n, protowire.BytesType), "globex")
	}
	got := make(chan []string, 1)
	w.serve(&instance{play: func(_ int, p *peer) error {
		p.activate(nil)
		out := []string{p.audits("Append", detail), p.audits("Append", forged), p.audits("Append", texts("", audit.Sealed)), p.audits("Append", texts("", "", "x"))}
		for _, method := range []string{"append", "AppendTx", "Export", "Seal"} {
			out = append(out, strings.Fields(p.audits(method, nil))[0])
		}
		got <- out
		return p.hold()
	}}, &w.instance, "a1")
	v := w.using("audit need")
	f := w.root.Context().Intercept(composition.Key, composition.RowInfo{ID: "echo:e1"}).Plugin(v, nil)
	w.want(f, kernel.Active)
	out := next(t, got)
	if !slices.Equal(out[:2], []string{"", ""}) || !strings.Contains(out[2], audit.ErrInvalid.Error()) || !strings.Contains(out[3], "needs an action") ||
		!slices.Equal(out[4:], slices.Repeat([]string{"12/unknown"}, 4)) {
		t.Errorf("the answers: %q", out)
	}
	_, _, read := consume(w, audit.Key)
	page, err := read.Export(tenantsfake.As(t.Context(), "default"), 0, 10)
	if err != nil || len(page.Events) != 2 {
		t.Fatalf("the chain of default = %+v, %v; want two events", page, err)
	}
	for _, e := range page.Events {
		if e.Row != "echo:e1" || e.Plugin != "plugin-1" || e.Actor != "https://issuer.example.com#alice" || e.Action != "acme.synced" || e.Object != "job-7" ||
			!maps.Equal(e.Detail, map[string]string{"count": "3"}) {
			t.Errorf("the event is %+v", e)
		}
	}
	for _, c := range chains.TenantCalls() {
		if c.Tenant != "default" {
			t.Errorf("%s was called for %q", c.Method, c.Tenant)
		}
	}
}

// consume returns the value of key for a consumer of its own.
func consume[T any](w *world, key kernel.Key[T]) (f *kernel.Fiber, c *kernel.Context, v T) {
	w.t.Helper()
	f = w.root.Plugin(kernel.Define(kernel.Plugin{ID: fmt.Sprintf("test/reads-%s", key.Name()), Inject: []kernel.Dep{kernel.Need(key)},
		Apply: func(of *kernel.Context, _ any) error { c, v = of, key.Of(of); return nil }}), nil)
	w.want(f, kernel.Active)
	return f, c, v
}
