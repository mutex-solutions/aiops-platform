// SPDX-License-Identifier: Apache-2.0

package deploy_test

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/test/internal/charts"
)

var update = flag.Bool("update", false, "write what the chart copies from the tree")

const (
	serverChart = root + "/deploy/helm/aiops"
	serverImage = "registry.example.com/aiops/aiops@sha256:2222222222222222222222222222222222222222222222222222222222222222"
)

var packaged = []string{"loki-21.2.0.tgz", "tempo-3.2.1.tgz", "grafana-14.4.1.tgz"}

// kept compares a file of the chart with want, which -update writes.
func kept(t *testing.T, file, want string) {
	t.Helper()
	if *update {
		if err := os.WriteFile(file, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != want {
		t.Errorf("%s is not what the tree gives (go test ./test/deploy -update writes it; %v)", file, err)
	}
}

// onCluster is a configuration of the compose file as the chart has it: the object store is the one
// of the values, and the data is where the pod has its disk. Both charts of a store expand a
// configuration once more.
func onCluster(t *testing.T, file, data string) string {
	t.Helper()
	s := read(t, compose+"/config/"+file)
	s = strings.ReplaceAll(s, "object-store:8333", "{{ .Values.global.objectStore.endpoint }}")
	s = strings.ReplaceAll(s, "region: us-east-1", "region: {{ .Values.global.objectStore.region }}")
	s = strings.ReplaceAll(s, "insecure: true", "insecure: {{ .Values.global.objectStore.insecure }}")
	return strings.ReplaceAll(s, "/data", data)
}

// What the chart copies stays what the compose file runs: the flags of the four stores that were
// read at the pins, the data sources, the dashboards and the rule files of the release.
func TestTheChartRunsWhatTheComposeFileRuns(t *testing.T) {
	values := read(t, serverChart+"/values.src.yaml")
	for name, text := range map[string]string{"logs-store.yaml": onCluster(t, "logs-store.yaml", "/var/loki"), "traces-store.yaml": onCluster(t, "traces-store.yaml", "/var/tempo"),
		"datasources.yaml": read(t, compose+"/config/dashboard-ui/datasources/datasources.yaml"), "dashboards.yaml": read(t, compose+"/config/dashboard-ui/dashboards/dashboards.yaml")} {
		mark := "@@" + name + "@@\n"
		if strings.Count(values, mark) != 1 {
			t.Fatalf("values.src.yaml has %q %d times", mark, strings.Count(values, mark))
		}
		var in strings.Builder
		for _, l := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
			in.WriteString(strings.TrimRight("      "+l, " ") + "\n")
		}
		values = strings.Replace(values, mark, in.String(), 1)
	}
	values = strings.Replace(values, "# The values of the chart aiops.", "# Written from values.src.yaml by go test ./test/deploy -update. Edit that file.\n#\n# The values of the chart aiops.", 1)
	kept(t, serverChart+"/values.yaml", values)
	for _, store := range []string{"metrics-store.yaml", "profiles-store.yaml"} {
		kept(t, serverChart+"/files/"+store, onCluster(t, store, "/data"))
	}
	same := func(from, to, pattern string) {
		t.Helper()
		if files, _ := filepath.Glob(filepath.Join(from, pattern)); *update && len(files) > 0 {
			if err := os.MkdirAll(to, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		want, got := map[string]bool{}, map[string]bool{}
		files, _ := filepath.Glob(filepath.Join(from, pattern))
		for _, f := range files {
			want[filepath.Base(f)] = true
			kept(t, filepath.Join(to, filepath.Base(f)), read(t, f))
		}
		files, _ = filepath.Glob(filepath.Join(to, pattern))
		for _, f := range files {
			got[filepath.Base(f)] = true
		}
		if !maps.Equal(want, got) {
			t.Errorf("%s holds %v, want %v", to, slices.Collect(maps.Keys(got)), slices.Collect(maps.Keys(want)))
		}
	}
	same(root+"/deploy/dashboards", serverChart+"/files/dashboards", "*.json")
	same(root+"/dist/bundles/aiops-stack/rules", serverChart+"/files/rules", "*.yaml")
	for _, id := range []string{"gateway-proxy", "grafana", "loki", "mimir", "pyroscope", "seaweedfs", "tempo"} { // the images that it starts
		same(compose+"/THIRD_PARTY_LICENSES", serverChart+"/THIRD_PARTY_LICENSES", id+"-*")
	}
}

const (
	ranges  = "networkPolicy: {clusterRanges: [192.0.2.0/24, 198.51.100.0/24]}\n"
	webhook = ranges + "platformHealth: {receiver: {webhook: {url: \"https://pager.example.org/x?token=t\"}}}\n"
)

func render(t testing.TB, h charts.Helm, values string, more ...string) []charts.Resource {
	t.Helper()
	all, err := h.Render(t, "aiops", "aiops-backends", values, append([]string{"--set", "kernel.image=" + serverImage}, more...)...)
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func workloads(all []charts.Resource) map[string]charts.Resource {
	out := map[string]charts.Resource{}
	for _, r := range all {
		if k := r["kind"]; k == "Deployment" || k == "StatefulSet" || k == "DaemonSet" {
			out[fmt.Sprint(charts.At(r, "metadata", "namespace"), "/", charts.At(r, "metadata", "name"))] = r
		}
	}
	return out
}

func TestTheChartAsksTheKernelOverTLS(t *testing.T) {
	all := render(t, charts.New(t, serverChart, packaged...), webhook)
	// The internal listener speaks TLS, to a probe too (ADR-067 decision 10).
	if b, _ := json.Marshal(charts.At(workloads(all)["aiops/kernel"], "spec", "template", "spec")); !strings.Contains(string(b), `{"path":"/healthz","port":"internal","scheme":"HTTPS"}`) {
		t.Errorf("the kernel is asked whether it is ready in clear text: %s", b)
	}
}

// Whatever fsGroup says, the root of a volume belongs to root, and the server takes a home of its own
// user alone (ADR-047 decision 14): the home is one directory below the volume, which it makes.
func TestTheChartHasTheServerMakeItsHome(t *testing.T) {
	c := charts.At(workloads(render(t, charts.New(t, serverChart, packaged...), webhook))["aiops/kernel"], "spec", "template", "spec", "containers").([]any)[0]
	var volume string
	for _, m := range charts.At(c, "volumeMounts").([]any) {
		if charts.At(m, "name") == "home" {
			volume, _ = charts.At(m, "mountPath").(string)
		}
	}
	args := charts.At(c, "args").([]any)
	home, _ := args[slices.Index(args, any("--home"))+1].(string)
	if volume == "" || filepath.Dir(home) != volume {
		t.Errorf("the home %q is not one directory below the volume %q", home, volume)
	}
	for _, e := range charts.At(c, "env").([]any) {
		if charts.At(e, "name") == "AIOPS_HOME" && charts.At(e, "value") != home {
			t.Errorf("AIOPS_HOME is %v and --home %s", charts.At(e, "value"), home)
		}
	}
}

func TestTheServerChart(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	values := filepath.Join(t.TempDir(), "values.yaml")
	if err := os.WriteFile(values, []byte(webhook), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := h.Run(t, "lint", h.Chart, "--namespace", "aiops-backends", "-f", values, "--set", "kernel.image="+serverImage); err != nil {
		t.Errorf("helm lint: %v\n%s", err, out)
	}
	all := render(t, h, webhook, "--set", "kernel.telemetryToken=true")
	charts.CheckImages(t, all, serverImage)
	w := workloads(all)
	want := []string{"aiops-backends/logs-store", "aiops-backends/metrics-store", "aiops-backends/profiles-store", "aiops-backends/traces-store",
		"aiops/dashboard-ui", "aiops/gateway", "aiops/kernel", "aiops/object-store"}
	if got := slices.Sorted(maps.Keys(w)); !slices.Equal(got, want) {
		t.Fatalf("the workloads are %v, want %v", got, want)
	}
	if k := w["aiops/kernel"]; charts.At(k, "spec", "replicas") != 1 || charts.At(k, "spec", "strategy", "type") != "Recreate" {
		t.Errorf("the kernel has %v replicas and the strategy %v", charts.At(k, "spec", "replicas"), charts.At(k, "spec", "strategy"))
	}
	for name, r := range w {
		pod := charts.At(r, "spec", "template", "spec")
		b, _ := json.Marshal(pod)
		if !strings.Contains(string(b), `"runAsNonRoot":true`) || strings.Contains(string(b), `"privileged":true`) || strings.Contains(string(b), "hostPath") {
			t.Errorf("%s runs as %s", name, b)
		}
		// Only the kernel has a token of the cluster.
		if auto := charts.At(pod, "automountServiceAccountToken"); (auto == true) != (name == "aiops/kernel") {
			t.Errorf("%s mounts the token of its account: %v", name, auto)
		}
	}
	for _, r := range all {
		if r["kind"] == "ClusterRole" || r["kind"] == "Role" {
			for _, rule := range charts.At(r, "rules").([]any) {
				if s := fmt.Sprint(rule); strings.Contains(s, "secrets") || strings.Contains(s, "*") {
					t.Errorf("%v may %s", charts.At(r, "metadata", "name"), s)
				}
			}
		}
	}

	// The backends: the configurations are those of the compose file with the addresses of the
	// cluster, each names the object store of the values, and only the gateway and the backends
	// come in.
	config := func(kind, name, key string) map[string]any {
		t.Helper()
		s, _ := charts.At(charts.Named(all, kind, name), "data", key).(string)
		var m map[string]any
		if err := yaml.Unmarshal([]byte(s), &m); err != nil || m == nil {
			t.Fatalf("%s/%s has no configuration at %s: %v", kind, name, key, err)
		}
		return m
	}
	for store, got := range map[string]map[string]any{"metrics-store": config("ConfigMap", "metrics-store", "metrics-store.yaml"), "profiles-store": config("ConfigMap", "profiles-store", "profiles-store.yaml"),
		"logs-store": config("ConfigMap", "logs-store", "config.yaml"), "traces-store": config("ConfigMap", "traces-store", "tempo.yaml")} {
		data := map[string]string{"logs-store": "/var/loki", "traces-store": "/var/tempo"}[store]
		text := strings.ReplaceAll(read(t, compose+"/config/"+store+".yaml"), "object-store:8333", "object-store.aiops.svc:8333")
		if data != "" {
			text = strings.ReplaceAll(text, "/data", data)
		}
		var want map[string]any
		if err := yaml.Unmarshal([]byte(text), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s runs with\n%v\nwant\n%v", store, got, want)
		}
	}
	fence := charts.Named(all, "NetworkPolicy", "backends")
	b, _ := json.Marshal(charts.At(fence, "spec"))
	if want := `{"ingress":[{"from":[{"podSelector":{}},{"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":"aiops"}},"podSelector":{"matchLabels":{"app.kubernetes.io/name":"gateway"}}}]}],"podSelector":{},"policyTypes":["Ingress"]}`; string(b) != want {
		t.Errorf("the fence of the backends is %s", b)
	}

	for _, name := range []string{"metrics-store", "dashboard-ui"} {
		b, _ := json.Marshal(charts.At(charts.Named(all, "NetworkPolicy", name), "spec", "egress"))
		if want := `{"to":[{"ipBlock":{"cidr":"0.0.0.0/0","except":["192.0.2.0/24","198.51.100.0/24","169.254.0.0/16"]}}]}`; !strings.Contains(string(b), want) {
			t.Errorf("%s may reach %s", name, b)
		}
	}

	// The addresses that the kernel renders into the gateway are services of the chart at a port that
	// they have, and the gateway mounts what the kernel writes.
	services := map[string][]string{}
	for _, r := range all {
		if r["kind"] != "Service" {
			continue
		}
		for _, p := range charts.At(r, "spec", "ports").([]any) {
			name := fmt.Sprint(charts.At(r, "metadata", "name"), ".", charts.At(r, "metadata", "namespace"), ".svc")
			services[name] = append(services[name], fmt.Sprint(charts.At(p, "port")))
		}
	}
	rows := patch(t, all, "chart.patch.yml")
	for role, addr := range charts.At(rows["gateway-renderer"], "config", "upstreams").(map[string]any) {
		host, port, _ := strings.Cut(addr.(string), ":")
		if !strings.Contains(host, ".") {
			host += ".aiops.svc"
		}
		if !slices.Contains(services[host], port) {
			t.Errorf("%s is at %v, and the services are %v", role, addr, services)
		}
	}
	if got := charts.At(rows["gateway-renderer"], "config", "configMap", "name"); got != "gateway-files" || charts.Named(all, "ConfigMap", "gateway-files")["data"] != nil {
		t.Errorf("the kernel writes %v, and Helm the data %v", got, charts.Named(all, "ConfigMap", "gateway-files")["data"])
	}
	if got := charts.At(rows["gateway-renderer"], "config", "maxConnections"); got != 4096 {
		t.Errorf("a gateway of 512Mi holds %v connections", got)
	}
	if rows["telemetry-otlp"]["enabled"] != true {
		t.Error("the kernel has a token and exports nothing")
	}
}

// The values of make charts-install: the case renders what that job installs, so a value that a
// template does not take fails here first.
func TestTheChartAsTheClusterGetsIt(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	all, err := h.Render(t, "aiops", "aiops-backends", read(t, root+"/deploy/helm/install-check.yaml"), "--set", "kernel.image="+serverImage, "--set", "networkPolicy.clusterRanges={192.0.2.0/24}")
	if err != nil {
		t.Fatal(err)
	}
	w := workloads(all)
	if len(w) != 8 {
		t.Errorf("the workloads are %v", slices.Sorted(maps.Keys(w)))
	}
	for name, r := range w {
		for _, c := range charts.At(r, "spec", "template", "spec", "containers").([]any) {
			if asks := charts.At(c, "resources", "requests"); asks != nil {
				t.Errorf("%s asks the one node for %v", name, asks)
			}
		}
	}
}

// patch returns the rows of the patch name of the kernel, which boot has to read, by id.
func patch(t *testing.T, all []charts.Resource, name string) map[string]map[string]any {
	t.Helper()
	text, _ := charts.At(charts.Named(all, "ConfigMap", "kernel-patch"), "data", name).(string)
	var rows []map[string]any
	if err := yaml.Unmarshal([]byte(text), &rows); err != nil {
		t.Fatalf("%v in\n%s", err, text)
	}
	out := map[string]map[string]any{}
	for _, r := range rows {
		out[fmt.Sprint(r["id"])] = r
	}
	return out
}

// The configs that the chart writes are ones that their rows take.
func TestTheRowsTakeThePatchOfTheChart(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	reg, _, _, err := dist.Load()
	if err != nil {
		t.Fatal(err)
	}
	all := render(t, h, webhook, "--set", "kernel.telemetryToken=true")
	rows := patch(t, all, "chart.patch.yml")
	text, _ := charts.At(charts.Named(all, "ConfigMap", "kernel-patch"), "data", "chart.patch.yml").(string)
	// A patch of a row that no bundle has ends the boot.
	if _, warnings, err := boot.Compose(boot.Sources{Profile: "self-host-full", Home: dist.Shipped(), Bundles: dist.Shipped(),
		Patches: []boot.File{{FS: fstest.MapFS{"chart.patch.yml": {Data: []byte(text)}}, Path: "chart.patch.yml"}}}, boot.Options{Server: true}); err != nil || len(warnings) > 0 {
		t.Errorf("the profile takes the patch of the chart with %v %v", err, warnings)
	}
	if len(rows) != 5 {
		t.Errorf("the patch has the rows %v", slices.Collect(maps.Keys(rows)))
	}
	for id, r := range rows {
		m, ok := reg.Modules["aiops/"+id]
		if !ok {
			t.Errorf("no plugin aiops/%s", id)
			continue
		}
		// A reference stands for a text, which is a certificate or an address where the row reads one.
		config := r["config"].(map[string]any)
		if id == "http-server" {
			delete(config, "tls") // it reads the pair, which TestTheSecretsOfASite makes
			config["listen"].(map[string]any)["edge"] = "127.0.0.1:8082"
		}
		text, _ := json.Marshal(config)
		text = bytes.ReplaceAll(text, []byte("${file:edge-url}"), []byte("https://edge.example.com"))
		cfg, err := boot.ParseConfig(id, regexp.MustCompile(`\$\{file:[a-z-]+\}`).ReplaceAll(bytes.ReplaceAll(text, []byte("${file:gateway-ca}"), nil), []byte("x")))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.Plugin.(kernel.Plugin).Decode(cfg); err != nil {
			t.Errorf("the row %s: %v", id, err)
		}
	}
}

// ADR-021 decisions 5 to 8 and ADR-026 decision 10: who hears of a dead kernel, and what the ruler
// gets.
func TestThePagePathIsWatchedFromOutsideTheKernel(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	router := func(all []charts.Resource) string {
		s, _ := charts.At(charts.Named(all, "Secret", "alert-router"), "stringData", "alert-router.yaml").(string)
		return s
	}
	all := render(t, h, webhook, "--set", "kernel.telemetryToken=true")
	var cfg struct {
		Route struct {
			Receiver string
			Routes   []struct {
				Receiver string
				Matchers []string
			}
		}
		Receivers []struct {
			Name     string
			Webhooks []map[string]any `yaml:"webhook_configs"`
		}
	}
	if err := yaml.Unmarshal([]byte(router(all)), &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Route.Routes) != 1 || cfg.Route.Routes[0].Receiver != "platform-health" || !slices.Equal(cfg.Route.Routes[0].Matchers, []string{`rule_group="platform-page-path"`}) ||
		len(cfg.Receivers) != 2 || cfg.Receivers[1].Webhooks[0]["url"] != "https://pager.example.org/x?token=t" || cfg.Receivers[1].Webhooks[0]["max_alerts"] == nil {
		t.Errorf("the alert router has %+v", cfg)
	}
	groups, _ := charts.At(charts.Named(all, "ConfigMap", "alert-rules"), "data").(map[string]any)
	group, _ := groups["platform-page-path.platform-page-path"].(string)
	if !strings.Contains(group, "absent_over_time(aiops_inventory_key_up[3m])") || !strings.Contains(group, "{{ $labels.key }}") {
		t.Errorf("the rules are %v", groups)
	}
	args := fmt.Sprint(charts.At(charts.At(charts.Named(all, "Job", "alert-rules"), "spec", "template", "spec", "containers").([]any)[0], "command"))
	if !strings.Contains(args, "platform-page-path") {
		t.Errorf("the job hands over %s", args)
	}
	// With no token of the kernel, or with its telemetry off, the group would fire for ever.
	for _, set := range []string{"kernel.telemetryToken=false", "kernel.telemetryToken=true,kernel.telemetryDisabled=true"} {
		all := render(t, h, webhook, "--set", set)
		if g, _ := charts.At(charts.Named(all, "ConfigMap", "alert-rules"), "data").(map[string]any); g["platform-page-path.platform-page-path"] != nil {
			t.Errorf("%s: the group is there", set)
		}
	}
	all = render(t, h, ranges+`platformHealth: {receiver: {email: {to: a@example.com, from: b@example.com, smarthost: "smtp.example.com:587", username: u, password: "p\"w"}}}`)
	if s := router(all); !strings.Contains(s, `auth_password: "p\"w"`) || strings.Contains(s, "webhook_configs") {
		t.Errorf("by mail the alert router has\n%s", s)
	}
	if s := router(render(t, h, ranges+"platformHealth: {receiver: none}")); strings.Contains(s, "platform-health") {
		t.Errorf("with nobody to tell, the alert router has\n%s", s)
	}
}

func TestTheServerChartRefuses(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	for name, c := range map[string]struct{ values, set, says string }{
		"no receiver":                      {"{}", "a=b", "platformHealth.receiver"},
		"no range of the cluster":          {"platformHealth: {receiver: none}", "a=b", "clusterRanges"},
		"the kernel as the receiver":       {`platformHealth: {receiver: {webhook: {url: "http://kernel.aiops.svc:8080/x"}}}`, "a=b", "address of the kernel"},
		"its public address as the same":   {`platformHealth: {receiver: {webhook: {url: "https://aiops.example.com/x"}}}`, "kernel.publicUrl=https://aiops.example.com", "address of the kernel"},
		"a mail with no relay":             {`platformHealth: {receiver: {email: {to: a@b, from: a@b}}}`, "a=b", "smarthost"},
		"an image by its tag":              {webhook, "gateway.image=envoyproxy/envoy:v1.40.2", "gateway.image"},
		"a server by its tag":              {webhook, "kernel.image=registry.example.com/aiops:1", "kernel.image"},
		"a stack with no gateway":          {webhook, "gateway.enabled=false", "self-host-full"},
		"aiops-only with a store":          {webhook, "profile=aiops-only", "aiops-only"},
		"another profile":                  {webhook, "profile=dev", "profile"},
		"a namespace with everything":      {webhook, "controlNamespace=aiops-backends", "namespace of its own"},
		"the bundled store somewhere else": {webhook, "global.objectStore.endpoint=s3.example.com:443", "objectStore.bundled"},
		"a remote plugin with no identity": {webhook + "plugins: {remote: [{name: a, image: \"r/a@sha256:" + strings.Repeat("3", 64) + "\", entrypoint: [/a]}]}\n", "a=b", "identitySecret"},
	} {
		if _, err := h.Render(t, "aiops", "aiops-backends", c.values, "--set", "kernel.image="+serverImage, "--set", c.set); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want a refusal with %q", name, err, c.says)
		}
	}
}

// aiops-only: the server alone, and nothing of the stack.
func TestTheChartForASiteWithItsOwnStores(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	all, err := h.Render(t, "aiops", "aiops-release", read(t, serverChart+"/values-aiops-only.yaml"), "--set", "kernel.image="+serverImage)
	if err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(workloads(all))); !slices.Equal(got, []string{"aiops/kernel", "aiops/object-store"}) {
		t.Errorf("the workloads are %v", got)
	}
	rows := patch(t, all, "chart.patch.yml")
	if len(rows) != 1 || charts.At(rows["http-server"], "config", "tls") != nil {
		t.Errorf("the patch is %v", rows)
	}
	charts.CheckImages(t, all, serverImage)
}

// An upstream process or a remote plugin runs only when the operator names it, and is fenced.
func TestOptionalProcessesAreOffAndFenced(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	image := func(n string) string { return "registry.example.com/x@sha256:" + strings.Repeat(n, 64) }
	all := render(t, h, webhook+"harnessSidecar: {image: \""+image("4")+"\"}\noncallEngine: {image: \""+image("5")+"\", port: 8081}\nplugins: {remote: [{name: remote-plugin-acme--tool, image: \""+image("6")+"\", entrypoint: [/plugin], identitySecret: acme-tool}]}\n")
	for name, port := range map[string]int{"harness-sidecar": 8080, "oncall-engine": 8081, "remote-plugin-acme--tool": 7443} {
		p := charts.At(charts.Named(all, "NetworkPolicy", name), "spec")
		b, _ := json.Marshal(charts.At(p, "ingress"))
		if want := fmt.Sprintf(`[{"from":[{"podSelector":{"matchLabels":{"app.kubernetes.io/name":"kernel"}}}],"ports":[{"port":%d}]}]`, port); string(b) != want || len(charts.At(p, "egress").([]any)) != 1 {
			t.Errorf("%s is fenced by %v", name, p)
		}
		if charts.Named(all, "Deployment", name) == nil || charts.Named(all, "Service", name) == nil {
			t.Errorf("%s does not run", name)
		}
	}
}

func TestEachChartInTheServerChartHasItsLicence(t *testing.T) {
	charts.CheckPackaged(t, serverChart, packaged...)
}

// secrets.sh writes every Secret and every key that the chart reads, with certificates that name what
// the gateway and the kernel are reached by.
func TestTheSecretsOfASite(t *testing.T) {
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl is not installed")
	}
	dir := t.TempDir()
	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(t.Context(), "sh", append([]string{serverChart + "/secrets.sh"}, args...)...)
		out, err := cmd.Output()
		return string(out), err
	}
	out, err := run("--database", "db.example.com:5432", "--edge-host", "edge.example.com", "--edge-host", "192.0.2.7", "--passwords", dir+"/passwords.sql")
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]map[string]string{}
	for d := yaml.NewDecoder(strings.NewReader(out)); ; {
		var r charts.Resource
		if d.Decode(&r) != nil {
			break
		}
		if r["kind"] != "Secret" {
			continue
		}
		data := map[string]string{}
		m, _ := r["data"].(map[string]any)
		for k, v := range m {
			s, _ := v.(string)
			b, err := base64.StdEncoding.DecodeString(s)
			if err != nil {
				t.Fatal(err)
			}
			data[k] = string(b)
		}
		have[fmt.Sprint(charts.At(r, "metadata", "namespace"), "/", charts.At(r, "metadata", "name"))] = data
	}
	refs := map[string]bool{}
	for _, m := range regexp.MustCompile(`\$\{file:([a-z0-9-]+)\}`).FindAllStringSubmatch(read(t, root+"/dist/bundles/aiops-base/bundle.yaml")+read(t, serverChart+"/templates/kernel.yaml"), -1) {
		refs[m[1]] = true
	}
	delete(refs, "telemetry-authorization") // which a running site issues
	kernel := have["aiops/aiops-kernel"]
	if kernel["edge-url"] != "https://edge.example.com:8443" {
		t.Errorf("an enrolment answers the address %q, want that of the first --edge-host", kernel["edge-url"])
	}
	for ref := range refs {
		if kernel[ref] == "" {
			t.Errorf("the kernel reads %s, and the Secret has no such key", ref)
		}
	}
	if len(kernel["kek-key"]) != 32 || !strings.HasPrefix(kernel["sql-runtime-dsn"], "postgres://aiops_s_runtime_login:") || !strings.HasSuffix(kernel["sql-runtime-dsn"], "@db.example.com:5432/aiops?sslmode=verify-full") {
		t.Errorf("the key has %d bytes and the connection string is %q", len(kernel["kek-key"]), kernel["sql-runtime-dsn"])
	}
	if have["aiops/aiops-object-store"]["AWS_SECRET_ACCESS_KEY"] != kernel["s3-secret-key"] || !maps.Equal(have["aiops/aiops-object-store"], have["aiops-backends/aiops-object-store"]) {
		t.Error("the kernel, the backends and the object store have different keys")
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(kernel["gateway-ca"]))
	for cert, names := range map[string][]string{have["aiops/aiops-gateway-tls"]["cert.pem"]: {"gateway", "gateway-replicas", "gateway.aiops.svc", "edge.example.com", "192.0.2.7"}, kernel["edge-cert"]: {"kernel-edge"}} {
		b, _ := pem.Decode([]byte(cert))
		c, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range names {
			if _, err := c.Verify(x509.VerifyOptions{Roots: pool, DNSName: n}); err != nil {
				t.Errorf("the certificate at %s: %v", n, err)
			}
		}
	}
	sql := read(t, dir+"/passwords.sql")
	if strings.Count(sql, "ALTER ROLE") != 5 || !strings.Contains(sql, strings.TrimPrefix(strings.Split(kernel["sql-runtime-dsn"], "@")[0], "postgres://aiops_s_runtime_login:")) {
		t.Errorf("the statements are %q", regexp.MustCompile(`'[^']*'`).ReplaceAllString(sql, "'…'"))
	}
	for _, args := range [][]string{{}, {"--database", "db", "--passwords", dir + "/x"}, {"--database", "db:1"}, {"--database", "db:1", "--passwords", dir + "/x", "--namespace", "A"}} {
		if out, err := run(args...); err == nil || out != "" {
			t.Errorf("secrets.sh %q wrote %d bytes, %v", args, len(out), err)
		}
	}
}

// The dashboards start before their token is issued and mount its key, so secrets.sh writes an empty
// one, as prepare.sh does. A value of nothing is no key: a cluster drops it, and the pod never starts.
func TestTheSecretsOfASiteHaveNoValueOfNothing(t *testing.T) {
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl is not installed")
	}
	out, err := exec.CommandContext(t.Context(), "sh", serverChart+"/secrets.sh", "--database", "db.example.com:5432", "--passwords", t.TempDir()+"/passwords.sql").Output()
	if err != nil {
		t.Fatal(err)
	}
	for d := yaml.NewDecoder(bytes.NewReader(out)); ; {
		var r charts.Resource
		if err := d.Decode(&r); err != nil {
			break
		}
		data, _ := r["data"].(map[string]any)
		for k, v := range data {
			if _, ok := v.(string); !ok {
				t.Errorf("the key %s of the Secret %v is %v", k, charts.At(r, "metadata", "name"), v)
			}
		}
	}
}

// The archives of a release install with the images that they were packaged with, and hold what each
// packages with its licence.
func TestTheChartsOfAReleaseArePackaged(t *testing.T) {
	h := charts.New(t, serverChart)
	from, out := t.TempDir(), t.TempDir()
	for name, file := range map[string]string{"helm": os.Getenv("AIOPS_HELM_BIN"), "k8s-monitoring-4.6.0.tgz": "", packaged[0]: "", packaged[1]: "", packaged[2]: ""} {
		if file == "" {
			file = filepath.Join(os.Getenv("AIOPS_CHART_ARCHIVES"), name)
		}
		if err := os.Symlink(file, filepath.Join(from, name)); err != nil {
			t.Fatal(err)
		}
	}
	ctl := "registry.example.com/aiops/aiopsctl@sha256:" + strings.Repeat("1", 64)
	run := func(server string) (string, error) {
		cmd := exec.CommandContext(t.Context(), "sh", "deploy/helm/package.sh", from, out, server, ctl)
		cmd.Dir = root
		b, err := cmd.CombinedOutput()
		return string(b), err
	}
	if s, err := run("registry.example.com/aiops/aiops:0.1.0"); err == nil || !strings.Contains(s, "by digest") {
		t.Errorf("a release image by its tag: %v: %s", err, s)
	}
	if s, err := run(serverImage); err != nil {
		t.Fatalf("%v: %s", err, s)
	}
	h.Chart = filepath.Join(out, "aiops-0.1.0.tgz")
	all, err := h.Render(t, "aiops", "aiops-backends", webhook)
	if err != nil {
		t.Fatal(err)
	}
	if got := charts.At(charts.At(charts.Named(all, "Deployment", "kernel"), "spec", "template", "spec", "containers").([]any)[0], "image"); got != serverImage {
		t.Errorf("the archive runs %v", got)
	}
	// Helm unpacks the charts that it packages, with every file as it was.
	for archive, want := range map[string][]string{"aiops-0.1.0.tgz": {"aiops/THIRD_PARTY_LICENSES/SOURCES", "aiops/secrets.sh", "aiops/values-aiops-only.yaml", "aiops/charts/loki/charts/rollout-operator/Chart.yaml",
		"aiops/charts/tempo/Chart.yaml", "aiops/charts/grafana/Chart.yaml"}, "aiops-agent-0.1.0.tgz": {"aiops-agent/THIRD_PARTY_LICENSES/Apache-2.0-LICENSE", "aiops-agent/values.schema.json", "aiops-agent/charts/k8s-monitoring/Chart.yaml"}} {
		b, err := exec.CommandContext(t.Context(), "tar", "-tzf", filepath.Join(out, archive)).Output()
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range want {
			if !slices.Contains(strings.Split(string(b), "\n"), w) {
				t.Errorf("%s holds no %s", archive, w)
			}
		}
		if s := string(b); strings.Contains(s, "values.src.yaml") || strings.Contains(s, "values.head.yaml") {
			t.Errorf("%s holds a source of its values", archive)
		}
	}
}
