// SPDX-License-Identifier: Apache-2.0

package calllog_test

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
)

func TestLog(t *testing.T) {
	var l calllog.Log
	a, b := tenantsfake.As(t.Context(), "acme"), tenantsfake.As(t.Context(), "globex")
	in, end := calllog.Entry(a)
	defer end()
	l.Add(t.Context(), "None")
	l.AddTenant(t.Context(), "Unrecorded")
	l.Add(tenantsfake.As(in, "globex"), "Driven", []byte("x"+calllog.Text(b)), []byte(calllog.Text(a)))
	l.AddTenant(b, "Own", []byte(calllog.Text(b)))
	want := []calllog.Call{{Method: "None"}, {Tenant: "globex", Method: "Driven", Driven: "acme", Holds: "acme"}, {Tenant: "globex", Method: "Own"}}
	if got := l.TenantCalls(); !slices.Equal(got, want) {
		t.Errorf("the log holds %+v, want %+v", got, want)
	}
	if err := calllog.Check(b, "x", calllog.Text(b)); err != nil {
		t.Error(err)
	}
	if err := calllog.Check(b, "x", calllog.Text(b)+calllog.Text(a)); err == nil {
		t.Error("an answer that holds the text of another tenant passes")
	}
	for row, bad := range map[string]bool{`(acme,"` + calllog.Text(a) + `")`: true, `(acme,"\\x` + hex.EncodeToString([]byte(calllog.Text(a))) + `")`: true, `(globex,"` + calllog.Text(b) + `")`: false} {
		if err := calllog.Row("globex", "s.t", row); (err != nil) != bad {
			t.Errorf("the row %s of globex: %v", row, err)
		}
	}
	if _, ok := in.Deadline(); !ok {
		t.Error("an entry point may take for ever")
	}
}

// Each fake that reads the tenant of a call records it: a call that a fake leaves out is one
// that no generated two-tenant case judges (ADR-065 decision 16).
func TestEachFakeThatReadsATenantRecordsIt(t *testing.T) {
	dirs, err := filepath.Glob(filepath.Join("..", "..", "*", "v*", "fake"))
	if err != nil || len(dirs) < 20 {
		t.Fatalf("%d fakes found: %v", len(dirs), err)
	}
	for _, dir := range dirs {
		files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		var src strings.Builder
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			src.Write(b)
		}
		if s := src.String(); strings.Contains(s, "tenants.FromContext(") && !strings.Contains(s, "calllog.Log\n") {
			t.Errorf("%s reads the tenant of a call and embeds no calllog.Log", dir)
		}
	}
}
