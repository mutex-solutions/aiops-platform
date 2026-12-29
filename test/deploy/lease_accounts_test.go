// SPDX-License-Identifier: Apache-2.0

package deploy_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
	"text/template"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/aiopsctl"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	"github.com/mutex-solutions/aiops-platform/test/internal/charts"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// objects reads the documents of a manifest by kind, namespace and name, with no label: those say which
// release made an object.
func objects(t *testing.T, manifest string) map[string]charts.Resource {
	t.Helper()
	out := map[string]charts.Resource{}
	for d := yaml.NewDecoder(strings.NewReader(manifest)); ; {
		var r charts.Resource
		if err := d.Decode(&r); errors.Is(err, io.EOF) {
			return out
		} else if err != nil {
			t.Fatalf("%v in\n%s", err, manifest)
		}
		if meta, _ := r["metadata"].(map[string]any); meta != nil {
			delete(meta, "labels")
			out[fmt.Sprint(r["kind"], " ", meta["namespace"], "/", meta["name"])] = r
		}
	}
}

// TestTheLeaseAccountsWithoutTheChart: aiopsctl prints for a site without the chart the accounts of the leases
// that the chart makes: the same objects with the same rights, for some namespaces and for all of them, with the
// nodes and without (ADR-019 decision 2). The template is one of text/template but for a few functions of Helm, which stand
// here, so the case needs no Helm.
func TestTheLeaseAccountsWithoutTheChart(t *testing.T) {
	d, err := testdist.Distribution()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir() // which trusts the distribution and has nothing else: the profile is the shipped one
	trusted.Write(t, home, d.Signed)
	prints := func(args ...string) (int, string, string) {
		var out, said bytes.Buffer
		code := aiopsctl.Run(t.Context(), append([]string{"lease", "accounts"}, args...), aiopsctl.Process{In: strings.NewReader(""), Out: &out, Err: &said, Dir: home, Files: os.DirFS("/"), Environ: []string{"AIOPS_HOME=" + home, "PWD=" + home}},
			aiopsctl.Distribution{Registry: d.Registry, Signed: d.Signed, Limits: boot.DefaultLimits(), Shipped: d.Shipped})
		return code, out.String(), said.String()
	}
	chart := template.New("leases")
	chart, err = chart.Funcs(template.FuncMap{
		"include": func(name string, data any) (string, error) {
			if chart.Lookup(name) == nil { // the labels, which the case leaves out
				return "{}", nil
			}
			var b strings.Builder
			err := chart.ExecuteTemplate(&b, name, data)
			return b.String(), err
		},
		"kindIs":  func(kind string, v any) bool { return v != nil && reflect.TypeOf(v).Kind().String() == kind },
		"nindent": func(_ int, s string) string { return s },
		"dict": func(pairs ...any) map[string]any {
			out := map[string]any{}
			for i := 0; i < len(pairs); i += 2 {
				out[pairs[i].(string)] = pairs[i+1]
			}
			return out
		},
		"list":   func(all ...any) []any { return all },
		"toJson": func(v any) (string, error) { b, err := json.Marshal(v); return string(b), err },
		"fail":   func(why string) (string, error) { return "", errors.New(why) },
	}).Parse(read(t, serverChart+"/templates/leases.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		leases map[string]any
		args   []string
	}{
		"some namespaces": {map[string]any{"enabled": true, "namespaces": []string{"shop", "pay"}}, []string{"--namespace", "shop", "--namespace", "pay", "--no-nodes", "--kernel-namespace", "aiops"}},
		"and the nodes":   {map[string]any{"enabled": true, "namespaces": []string{"shop"}, "nodes": true}, []string{"--namespace", "shop", "--kernel-namespace", "aiops"}},
		"all namespaces":  {map[string]any{"enabled": true, "allNamespaces": true}, []string{"--all-namespaces", "--kernel-namespace", "aiops"}},
	} {
		var rendered bytes.Buffer
		if err := chart.Execute(&rendered, map[string]any{"Values": map[string]any{"controlNamespace": "aiops", "kernel": map[string]any{"leases": c.leases}}}); err != nil {
			t.Fatal(err)
		}
		code, out, said := prints(c.args...)
		want, got := objects(t, rendered.String()), objects(t, out)
		if len(want) < 15 {
			t.Fatalf("the chart gives %d objects", len(want))
		}
		if code != 0 || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: exit %d, %s; aiopsctl prints\n%v\nand the chart gives\n%v", name, code, said, got, want)
		}
	}
	for want, args := range map[string][]string{"--all-namespaces": {}, "not both": {"--all-namespaces", "--namespace", "shop"}, "no name of a namespace": {"--namespace", "a: b"}} {
		if code, out, said := prints(args...); code != 2 || out != "" || !strings.Contains(said, want) {
			t.Errorf("lease accounts %q: exit %d, %q, %q; want a usage error with %q", args, code, out, said, want)
		}
	}
}
