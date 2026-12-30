// SPDX-License-Identifier: Apache-2.0

package deploy_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/test/internal/charts"
)

func TestTheChartMountsRegistryCredentialsForTheServer(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	const registries = `kernel:
  registries:
    - host: registry.example.org:5443
      existingSecret: plugin-pulls
      key: docker.json
    - host: "[::1]:5000"
    - host: mirror.example.org
      existingSecret: mirror-pulls
`
	all := render(t, h, webhook+registries)
	if _, ok := patch(t, all, "chart.patch.yml")["plugin-manager"]; ok {
		t.Error("the chart patch has a plugin-manager row")
	}
	want := []map[string]string{
		{"host": "registry.example.org:5443", "credentials": "/etc/aiops/registries/0/config.json"},
		{"host": "[::1]:5000", "credentials": ""},
		{"host": "mirror.example.org", "credentials": "/etc/aiops/registries/2/config.json"},
	}
	pod := charts.At(workloads(all)["aiops/kernel"], "spec", "template", "spec")
	container := charts.At(pod, "containers").([]any)[0]
	var list []map[string]string
	if err := json.Unmarshal([]byte(chartRegistryEnv(all)), &list); err != nil || !reflect.DeepEqual(list, want) {
		t.Error("the kernel's registry variable should be a JSON list of hosts and credential paths")
	}
	mounts := map[string]any{}
	for _, m := range charts.At(container, "volumeMounts").([]any) {
		mounts[charts.At(m, "name").(string)] = m
	}
	volumes := map[string]any{}
	for _, v := range charts.At(pod, "volumes").([]any) {
		volumes[charts.At(v, "name").(string)] = v
	}
	for _, w := range []struct{ name, dir, secret, key string }{
		{"registry-0", "/etc/aiops/registries/0", "plugin-pulls", "docker.json"},
		{"registry-2", "/etc/aiops/registries/2", "mirror-pulls", ".dockerconfigjson"},
	} {
		m, v := mounts[w.name], charts.At(volumes[w.name], "secret")
		items := []any{map[string]any{"key": w.key, "path": "config.json"}}
		if charts.At(m, "mountPath") != w.dir || charts.At(m, "readOnly") != true || charts.At(m, "subPath") != nil ||
			charts.At(v, "secretName") != w.secret || charts.At(v, "optional") != true || charts.At(v, "defaultMode") != 0o440 ||
			!reflect.DeepEqual(charts.At(v, "items"), items) || charts.Named(all, "Secret", w.secret) != nil {
			t.Errorf("%s is not a read-only directory with the selected key of an existing optional Secret: %v %v", w.name, m, v)
		}
	}
	if mounts["registry-1"] != nil || volumes["registry-1"] != nil {
		t.Error("an anonymous registry has a mount")
	}
	annotation := func(all []charts.Resource) any {
		return charts.At(workloads(all)["aiops/kernel"], "spec", "template", "metadata", "annotations", "aiops/registries")
	}
	changed := render(t, h, webhook+strings.Replace(registries, "mirror.example.org", "other.example.org", 1))
	if a := annotation(all); a == nil || a == annotation(changed) {
		t.Error("a change to a registry host does not start the kernel again")
	}
}

func chartRegistryEnv(all []charts.Resource) string {
	container := charts.At(workloads(all)["aiops/kernel"], "spec", "template", "spec", "containers").([]any)[0]
	for _, e := range charts.At(container, "env").([]any) {
		if charts.At(e, "name") == "AIOPS_REF_REGISTRIES" {
			value, _ := charts.At(e, "value").(string)
			return value
		}
	}
	return ""
}

func TestTheChartLeavesExactRegistryChecksToTheRow(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	const registries = `kernel:
  registries:
    - host: registry.example.org
    - host: Registry.example.org:443
    - host: "[::ffff:192.0.2.1]"
    - host: "[0:0:0:0:0:ffff:c000:0201]:443"
    - host: "[1::2::3]:65536"
`
	if value := chartRegistryEnv(render(t, h, webhook+registries)); value == "" {
		t.Error("the chart should pass the list to the row")
	}
	if value := chartRegistryEnv(render(t, h, webhook)); value != "" {
		t.Error("the chart should not supply registry settings when none are given")
	}
}

func TestTheChartRefusesBadRegistryValues(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	for value, says := range map[string]string{
		`{host: registry.example.org}`:                      "kernel.registries is a list",
		`[registry.example.org]`:                            "has only host, existingSecret and key fields",
		`[{host: registry.example.org, credentials: nope}]`: "has only host, existingSecret and key fields",
		`[{}]`: ".host is an OCI registry authority",
		`[{host: "https://registry.example.org"}]`:            ".host is an OCI registry authority",
		`[{host: "registry.example.org/repo"}]`:               ".host is an OCI registry authority",
		`[{host: "*.example.org"}]`:                           ".host is an OCI registry authority",
		`[{host: "registry .example.org"}]`:                   ".host is an OCI registry authority",
		`[{host: '"registry.example.org"'}]`:                  ".host is an OCI registry authority",
		`[{host: registry}, {host: registry}]`:                "repeats a registry host",
		`[{host: registry, existingSecret: [pulls]}]`:         ".existingSecret names a Secret",
		`[{host: registry, existingSecret: elsewhere/pulls}]`: ".existingSecret names a Secret",
		`[{host: registry, key: config.json}]`:                ".key names a key of existingSecret",
		`[{host: registry, existingSecret: pulls, key: ./x}]`: ".key names a key of existingSecret",
	} {
		if _, err := h.Render(t, "aiops", "aiops-backends", webhook+"kernel: {registries: "+value+"}\n", "--set", "kernel.image="+serverImage); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("kernel.registries %s: %v; want %q", value, err, says)
		}
	}
}
