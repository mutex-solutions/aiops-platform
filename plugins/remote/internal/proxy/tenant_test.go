// SPDX-License-Identifier: Apache-2.0

package proxy_test

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// info sends the callback method of tenants with payload and handle as they are, and returns
// the answer as the wire has it, "<number>=<text>" for each field, or the refusal.
func (p *peer) info(method string, payload, handle []byte) string {
	n, err := p.send(&remotev0.PluginFrame{Message: &remotev0.PluginFrame_Callback{Callback: &remotev0.Callback{Activation: p.open.Activation,
		Definition: "tenants@0.2", Method: method, Payload: payload, Handle: handle, TimeoutMs: 5000}}})
	if err != nil {
		return err.Error()
	}
	f := p.await(func(f *remotev0.KernelFrame) bool { return f.GetResult() != nil && f.Re == n })
	if st := f.GetResult().GetStatus(); f == nil || st.GetCode() != 0 {
		return strings.TrimSuffix(reason(st)+" "+st.GetMessage(), " ")
	}
	var fields []string
	for b := f.GetResult().GetPayload(); len(b) > 0; {
		num, typ, k := protowire.ConsumeTag(b)
		if k < 0 || typ != protowire.BytesType {
			return fmt.Sprintf("the answer %x is no record", f.GetResult().GetPayload())
		}
		v, m := protowire.ConsumeBytes(b[k:])
		fields, b = append(fields, fmt.Sprintf("%d=%s", num, v)), b[k+max(m, 0):]
	}
	return strings.Join(fields, " ")
}

// An instance whose manifest uses tenants reads the record of the tenant of its connection
// (00-decisions.md section 4.1; ADR-041 decision 13 and its addition on this callback): what
// the directory holds at the call, its id, plan, status and cohort alone. The request has no
// field, so an instance that writes a tenant into one, or into the handle, reads its own. No
// other method of the directory is a callback, and an error of its store stays here.
func TestTheRecordOfTheTenantOfTheConnection(t *testing.T) {
	w := newWorld(t)
	record := tenants.Record{ID: "default", Plan: "team", Status: tenants.StatusActive, Cohort: "early", Pool: "shared-2", Cell: "cell-7"}
	w.tenants.Put(record, tenants.Limits{Version: 1})
	w.tenants.Put(tenants.Record{ID: "globex", Plan: "other", Status: tenants.StatusActive, Cohort: "other"}, tenants.Limits{Version: 1})
	var named []byte // a request that names globex in each field that a reply has, and in one more
	for n := protowire.Number(1); n <= 5; n++ {
		named = protowire.AppendString(protowire.AppendTag(named, n, protowire.BytesType), "globex")
	}
	got := make(chan []string, 1)
	w.serve(&instance{play: func(_ int, p *peer) error {
		p.activate(nil)
		out := []string{p.info("Info", nil, nil), p.info("Info", named, nil), p.info("Info", nil, []byte("globex"))}
		for _, method := range []string{"info", "Record", "Limits", "List", "Enabled", "Overlay", "Bindings", "PutBinding", "PlatformUsers", "Check", "Mint", "Tree"} {
			out = append(out, cmp.Or(strings.Fields(p.info(method, named, nil))...))
		}
		suspended := record
		suspended.Status = "suspended"
		w.tenants.Put(suspended, tenants.Limits{Version: 2})
		out = append(out, p.info("Info", nil, nil))
		w.tenants.Break()
		got <- append(out, p.info("Info", nil, nil))
		return p.hold()
	}}, &w.instance, "a1")
	f := w.root.Plugin(w.using("tenants need"), nil)
	w.want(f, kernel.Active)
	const own = "1=default 2=team 3=active 4=early"
	want := slices.Concat([]string{own, own, own}, slices.Repeat([]string{"12/unknown"}, 12),
		[]string{"1=default 2=team 3=suspended 4=early", "2/ the provider of tenants failed"})
	if g := next(t, got); !slices.Equal(g, want) {
		t.Errorf("the answers:\n%s\nwant:\n%s", strings.Join(g, "\n"), strings.Join(want, "\n"))
	}
	for _, c := range w.tenants.Calls() {
		if c.Method != "Record" || c.Tenant != "default" {
			t.Errorf("the directory was called with %s for the tenant %q, want Record for default alone", c.Method, c.Tenant)
		}
	}
	w.want(f, kernel.Active)
}
