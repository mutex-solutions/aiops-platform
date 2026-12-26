// SPDX-License-Identifier: Apache-2.0

package core_test

import (
	"encoding/json"
	"encoding/pem"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"k8s.io/client-go/rest"

	"github.com/mutex-solutions/aiops-platform/plugins/tool-kubernetes-read/internal/core"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	toolsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The closed list is that of ADR-053 decision 12, which owns it: a kind is written there first.
func TestTheKindsAreTheListOfADR053(t *testing.T) {
	record, err := os.ReadFile("../../../../docs/adr/ADR-053-read-tools-and-routes.md")
	if err != nil {
		t.Fatal(err)
	}
	_, list, _ := strings.Cut(string(record), "are a closed list in its code:")
	list, _, _ = strings.Cut(list, "An addition is a line here")
	var want []string
	for _, k := range regexp.MustCompile("`([A-Za-z]+)`").FindAllStringSubmatch(list, -1) {
		want = append(want, k[1])
	}
	slices.Sort(want)
	for name, path := range core.Kinds() {
		for _, barred := range []string{"secret", "serviceaccount", "role", "token", "certificatesigning"} {
			if strings.Contains(strings.ToLower(name+path), barred) {
				t.Errorf("the closed list has %s at %s", name, path)
			}
		}
	}
	if got := slices.Sorted(maps.Keys(core.Kinds())); len(want) == 0 || !slices.Equal(got, want) {
		t.Errorf("the code reads\n%v\nand ADR-053 lists\n%v", got, want)
	}
}

// With no secret named the row reads the cluster of its pod, for the tenant of a site with one and no
// other (ADR-053 decision 14).
func TestTheClusterOfThePodIsThatOfTheSite(t *testing.T) {
	var asked atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if r.Header.Get("Authorization") != "Bearer of-the-pod" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"Node","metadata":{"name":"node-1"}}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("KUBERNETES_SERVICE_HOST", "") // and so the kernel is in no cluster
	find := rest.InClusterConfig

	root := kerneltest.New(t)
	fake, tp := toolsfake.New()
	_, dp := dialerfake.New()
	_, sp := secretsfake.New()
	_, cp := clockfake.New()
	kerneltest.Mount(root, tp, dp, sp, cp, kernel.Define(kernel.Plugin{ID: "test/tool",
		Inject: []kernel.Dep{kernel.Need(tools.Key), kernel.Need(dialer.Key), kernel.Need(secrets.Key), kernel.Need(clock.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			return core.ApplyIn(c, &core.Config{Timeout: 1 << 34, MaxBytes: 1 << 20}, func() (*rest.Config, error) { return find() })
		}}))
	tool, ok := fake.Contribution(core.Name)
	if !ok {
		t.Fatal("the row registers no tool")
	}
	describe := func(tenant string) error {
		_, err := tool.Describe(tenantsfake.As(t.Context(), tenant))
		return err
	}
	call := func(tenant string) (*tools.InvokeResult, error) {
		return tool.Invoke(tenantsfake.As(t.Context(), tenant), &tools.InvokeRequest{Name: core.Name, Args: json.RawMessage(`{"operation":"get","kind":"Node","name":"node-1"}`)})
	}
	if err := describe("default"); !errors.Is(err, tools.ErrPrerequisite) {
		t.Errorf("a kernel in no cluster: %v, want ErrPrerequisite", err)
	}
	find = func() (*rest.Config, error) {
		return &rest.Config{Host: srv.URL, BearerToken: "of-the-pod",
			TLSClientConfig: rest.TLSClientConfig{CAData: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})}}, nil
	}
	if err := describe("default"); err != nil {
		t.Error(err)
	}
	if r, err := call("default"); err != nil || !strings.Contains(r.Body, "name: node-1") {
		t.Errorf("the tenant default: %+v, %v", r, err)
	}
	if err := describe("acme"); !errors.Is(err, tools.ErrPrerequisite) {
		t.Errorf("Describe for another tenant: %v, want ErrPrerequisite", err)
	}
	if _, err := call("acme"); !errors.Is(err, tools.ErrPrerequisite) || asked.Load() != 1 {
		t.Errorf("a call for another tenant: %v and %d requests in all, want ErrPrerequisite and the one", err, asked.Load())
	}
}
