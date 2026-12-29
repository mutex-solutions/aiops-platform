// SPDX-License-Identifier: Apache-2.0

package deploy_test

import (
	"bytes"
	"cmp"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/dist"
	updatecheck "github.com/mutex-solutions/aiops-platform/plugins/update-check"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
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
	datasources := strings.NewReplacer("user: aiops_s_reader_login", `user: "{{ .Values.global.database.rolePrefix }}s_reader_login"`, "database: aiops", `database: "{{ .Values.global.database.name }}"`,
		// The 1 stands outside of the template: the packaged chart writes a text that begins with a brace in quotes, and the
		// dashboards want a number. templates/checks.yaml takes the versions 10 to 19.
		"postgresVersion: 1600", "postgresVersion: 1{{ sub (int .Values.global.database.majorVersion) 10 }}00").Replace(read(t, compose+"/config/dashboard-ui/datasources/datasources.yaml"))
	for name, text := range map[string]string{"logs-store.yaml": onCluster(t, "logs-store.yaml", "/var/loki"), "traces-store.yaml": onCluster(t, "traces-store.yaml", "/var/tempo"),
		"datasources.yaml": datasources, "dashboards.yaml": read(t, compose+"/config/dashboard-ui/dashboards/dashboards.yaml")} {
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
	same(boards, serverChart+"/files/dashboards", "*.json")
	same(root+"/dist/bundles/aiops-stack/rules", serverChart+"/files/rules", "*.yaml")
	for _, id := range []string{"gateway-proxy", "grafana", "loki", "mimir", "pyroscope", "seaweedfs", "tempo"} { // the images that it starts
		same(compose+"/THIRD_PARTY_LICENSES", serverChart+"/THIRD_PARTY_LICENSES", id+"-*")
	}
	// The archive has the rules, so it has the notices of the upstreams from which they start (08 section 5.1, L7 and
	// L17). NOTICE ends with them, and tools/rulelint holds that each is there.
	_, notices, _ := strings.Cut(read(t, root+"/NOTICE"), "\nAlert rules that start from upstream rules")
	kept(t, serverChart+"/THIRD_PARTY_LICENSES/rules-NOTICE", "Alert rules that start from upstream rules"+notices)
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

// kernel.updateCheck reaches the server, and an off without quotes, which YAML takes for false, is off too
// (ADR-069 decision 8).
func TestTheChartPassesTheUpdateCheck(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	for value, want := range map[string]string{"": "on", `"on"`: "on", `"off"`: "off", "off": "off", "log": "log", "null": "on"} {
		values := webhook
		if value != "" {
			values += "kernel: {updateCheck: " + value + "}\n"
		}
		env := map[string]string{}
		c := charts.At(workloads(render(t, h, values))["aiops/kernel"], "spec", "template", "spec", "containers").([]any)[0]
		for _, e := range charts.At(c, "env").([]any) {
			v, ok := charts.At(e, "value").(string)
			if !ok && charts.At(e, "value") != nil {
				t.Errorf("with %q the variable %v is no text", value, e)
			}
			env[fmt.Sprint(charts.At(e, "name"))] = v
		}
		if mode, method, _ := updatecheck.Flags(func(n string) string { return env[n] }); mode != want || method != "helm" {
			t.Errorf("with updateCheck: %s the server is told %s, installed by %s; want %s", value, mode, method, want)
		}
	}
}

// podAnnotations of the site go on every pod of ours, and the chart's own annotations, which
// roll a pod when its patch or configuration changes, win a clash. Where the chart writes no
// such key on a pod, the site's value for it stands, so each pod is compared with a render
// without podAnnotations: every annotation the chart itself sets must be unchanged.
func TestTheChartAddsThePodAnnotationsOfTheSite(t *testing.T) {
	ours := map[string]bool{"gateway": true, "kernel": true, "object-store": true,
		"metrics-store": true, "profiles-store": true, "alert-rules": true}
	podAnnotations := func(all []charts.Resource) map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, r := range all {
			name, _ := charts.At(r, "metadata", "name").(string)
			if !ours[name] || (r["kind"] != "Deployment" && r["kind"] != "StatefulSet" && r["kind"] != "Job") {
				continue
			}
			ann, _ := charts.At(r, "spec", "template", "metadata", "annotations").(map[string]any)
			out[name] = ann
		}
		return out
	}
	h := charts.New(t, serverChart, packaged...)
	own := podAnnotations(render(t, h, webhook))
	all := podAnnotations(render(t, h, webhook+
		"podAnnotations: &pods {example.com/team: platform, aiops/patch: of-the-site, aiops/config: of-the-site, aiops/alert-router: of-the-site}\n"+
		"logsStore: {loki: {podAnnotations: *pods}}\ntracesStore: {podAnnotations: *pods}\ndashboardUi: {podAnnotations: *pods}\n")) // the chart does not render without them
	for name := range ours {
		ann, seen := all[name]
		if !seen {
			t.Errorf("no pod template of %s was rendered", name)
			continue
		}
		if ann["example.com/team"] != "platform" {
			t.Errorf("%s has the pod annotations %v, want example.com/team: platform among them", name, ann)
		}
		for key, want := range own[name] {
			if ann[key] != want {
				t.Errorf("%s lets the site still its rollout: %s is %v, want the chart's own %v", name, key, ann[key], want)
			}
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

// The first start of a site has no file for the proxy until the kernel has rendered one. The pod waits for it, and
// says so, where the proxy would end and be started again.
func TestTheGatewayWaitsForItsFirstFile(t *testing.T) {
	pod := charts.At(workloads(render(t, charts.New(t, serverChart, packaged...), webhook))["aiops/gateway"], "spec", "template", "spec")
	first, _ := charts.At(pod, "initContainers").([]any)
	if len(first) != 1 || charts.At(first[0], "image") != charts.At(charts.At(pod, "containers").([]any)[0], "image") {
		t.Fatalf("the gateway starts behind %v", first)
	}
	command := texts(charts.At(first[0], "command"))
	if mounts, _ := json.Marshal(charts.At(first[0], "volumeMounts")); len(command) != 3 || !strings.Contains(string(mounts), `{"mountPath":"/etc/gateway","name":"files","readOnly":true}`) {
		t.Fatalf("it runs %q with %s", command, mounts)
	}
	dir := t.TempDir()
	waits(t, exec.CommandContext(t.Context(), command[0], command[1], strings.ReplaceAll(command[2], "/etc/gateway", dir)), "waiting for "+dir+"/bootstrap.json", func() {
		if err := os.WriteFile(dir+"/bootstrap.json", []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	})
}

// waits holds cmd to a wait: it says what it waits for, goes on until come has made that, and then ends well.
func waits(t *testing.T, cmd *exec.Cmd, says string, come func()) {
	t.Helper()
	var said bytes.Buffer
	cmd.Stdout = &said
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	select {
	case err := <-ended:
		t.Fatalf("it ends before there is what it waits for: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	come()
	select {
	case err := <-ended:
		if err != nil || !strings.Contains(said.String(), says) {
			t.Errorf("it ends with %v and has said %q, want %q", err, said.String(), says)
		}
	case <-time.After(20 * time.Second):
		t.Error("it waits on, and what it waits for is there")
	}
}

// Without an object store the stores of profiles, logs and traces end within seconds, and that of metrics after a
// minute or two. So each pod waits for it first, in the packaged charts too, and at the address of the values.
func TestTheStoresWaitForTheObjectStore(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	all := render(t, h, webhook)
	w := workloads(all)
	image := charts.At(charts.At(w["aiops/object-store"], "spec", "template", "spec", "containers").([]any)[0], "image")
	for _, store := range []string{"logs-store", "metrics-store", "profiles-store", "traces-store"} {
		pod := charts.At(w["aiops-backends/"+store], "spec", "template", "spec")
		first, _ := charts.At(pod, "initContainers").([]any)
		if len(first) != 1 || charts.At(first[0], "image") != image {
			t.Errorf("%s starts behind %v", store, first)
			continue
		}
		c, _ := json.Marshal(first[0])
		v, _ := json.Marshal(charts.At(pod, "volumes"))
		for _, want := range []string{`"command":["sh","/etc/aiops-wait/wait.sh"]`, `"readOnlyRootFilesystem":true`, `"volumeMounts":[{"mountPath":"/etc/aiops-wait","name":"wait","readOnly":true}]`} {
			if !strings.Contains(string(c), want) {
				t.Errorf("%s waits with %s, want %s", store, c, want)
			}
		}
		if !strings.Contains(string(v), `{"configMap":{"name":"wait-for-object-store"},"name":"wait"}`) {
			t.Errorf("%s has the volumes %s", store, v)
		}
	}
	script := func(all []charts.Resource) string {
		s, _ := charts.At(charts.Named(all, "ConfigMap", "wait-for-object-store"), "data", "wait.sh").(string)
		return s
	}
	if own := script(render(t, h, webhook, "--set", "objectStore.bundled=false,global.objectStore.endpoint=s3.example.com:443,global.objectStore.insecure=false")); !strings.Contains(own, "at=https://s3.example.com:443/\n") {
		t.Errorf("for a store of the site they wait with\n%s", own)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	at := l.Addr().String()
	_ = l.Close()
	const bundled = "object-store.aiops.svc:8333"
	if !strings.Contains(script(all), "at=http://"+bundled+"/\n") {
		t.Fatalf("they wait with\n%s", script(all))
	}
	cmd := exec.CommandContext(t.Context(), "sh", "-c", strings.ReplaceAll(script(all), bundled, at))
	cmd.Env = append(os.Environ(), "no_proxy=127.0.0.1")
	waits(t, cmd, "waiting for the object store at http://"+at+"/", func() {
		l, err := net.Listen("tcp", at)
		if err != nil {
			t.Fatal(err)
		}
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }), ReadHeaderTimeout: time.Minute}
		t.Cleanup(func() { _ = srv.Close() })
		go func() { _ = srv.Serve(l) }()
	})
}

// Every pod has the annotations of the site, those of the packaged charts by the values of these, and what the
// chart writes on a pod itself stays.
func TestTheAnnotationsOfTheSiteAreOnEveryPod(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	const site = webhook + "podAnnotations: &pods {example.com/team: platform, aiops/patch: theirs, aiops/config: theirs}\nlogsStore: {loki: {podAnnotations: *pods}}\ntracesStore: {podAnnotations: *pods}\ndashboardUi: {podAnnotations: *pods}\n"
	more := []string{"--set", "oncallEngine.image=r/a@sha256:" + strings.Repeat("3", 64)}
	of := func(all []charts.Resource) map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, r := range all {
			if charts.At(r, "spec", "template", "spec") != nil {
				out[fmt.Sprint(charts.At(r, "metadata", "name"))], _ = charts.At(r, "spec", "template", "metadata", "annotations").(map[string]any)
			}
		}
		return out
	}
	plain, with := of(render(t, h, webhook, more...)), of(render(t, h, site, more...))
	if len(with) != 10 {
		t.Errorf("the pods are %v", slices.Sorted(maps.Keys(with)))
	}
	for name, has := range with {
		if has["example.com/team"] != "platform" {
			t.Errorf("%s has the annotations %v", name, has)
		}
		for k, v := range plain[name] {
			if has[k] != v {
				t.Errorf("%s had %s: %v, and with those of the site %v", name, k, v, has[k])
			}
		}
	}
	if _, err := h.Render(t, "aiops", "aiops-backends", webhook+"podAnnotations: {a: b}\n", "--set", "kernel.image="+serverImage); err == nil || !strings.Contains(err.Error(), "podAnnotations does not reach") {
		t.Errorf("a packaged chart with none of them: %v", err)
	}
}

// The dashboards write their queries for the version of the server that the site names, as a number.
func TestTheDashboardsKnowTheVersionOfTheDatabase(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	for set, want := range map[string]int{"a=b": 1600, "global.database.majorVersion=18": 1800} {
		text, _ := charts.At(charts.Named(render(t, h, webhook, "--set", set), "ConfigMap", "dashboard-ui"), "data", "datasources.yaml").(string)
		var file struct {
			Datasources []struct {
				Name string
				Data map[string]any `yaml:"jsonData"`
			}
		}
		if err := yaml.Unmarshal([]byte(text), &file); err != nil {
			t.Fatal(err)
		}
		got := map[string]any{}
		for _, d := range file.Datasources {
			got[d.Name] = d.Data["postgresVersion"]
		}
		if got["Kernel"] != want {
			t.Errorf("with %s the versions of the data sources are %v, want %d", set, got, want)
		}
	}
}

// ADR-019 decisions 2 and 5: with leases there is an account for each action with the least that it needs, and
// the lease issuer, which may ask for their tokens, make a Secret and delete it, and read none.
func TestTheAccountsOfTheLeases(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	may := func(all []charts.Resource, kind, name string) string {
		var out []string
		for _, rule := range charts.At(charts.Named(all, kind, name), "rules").([]any) {
			b, _ := json.Marshal(rule)
			out = append(out, string(b))
		}
		return strings.Join(out, " ")
	}
	bound := func(all []charts.Resource, name string) (out []string) {
		for _, r := range all {
			if k := fmt.Sprint(r["kind"]); strings.HasSuffix(k, "Binding") && charts.At(r, "roleRef", "name") == name {
				subject, _ := json.Marshal(charts.At(r, "subjects"))
				out = append(out, fmt.Sprint(k, " ", charts.At(r, "metadata", "namespace"), " ", string(subject)))
			}
		}
		return out
	}
	for _, r := range render(t, h, webhook) {
		if b, _ := json.Marshal(r); strings.Contains(string(b), "aiops-lease") {
			t.Errorf("with no leases there is %s", b)
		}
	}
	some := render(t, h, webhook, "--set", "kernel.leases.enabled=true", "--set", "kernel.leases.namespaces={shop,pay}")
	every := render(t, h, webhook, "--set", "kernel.leases.enabled=true", "--set", "kernel.leases.allNamespaces=true")
	for account, want := range map[string]string{
		"lease-restart":    `{"apiGroups":["apps"],"resources":["deployments","statefulsets","daemonsets"],"verbs":["get","patch"]}`,
		"lease-scale":      `{"apiGroups":["apps"],"resources":["deployments/scale","statefulsets/scale"],"verbs":["get","patch"]}`,
		"lease-rollback":   `{"apiGroups":["apps"],"resources":["deployments"],"verbs":["get","patch"]}`,
		"lease-delete-pod": `{"apiGroups":[""],"resources":["pods"],"verbs":["get","delete"]}`,
	} {
		subject := ` [{"kind":"ServiceAccount","name":"` + account + `","namespace":"aiops-leases"}]`
		listed, all := []string{"RoleBinding shop" + subject, "RoleBinding pay" + subject}, []string{"ClusterRoleBinding <nil>" + subject}
		if got := may(some, "ClusterRole", "aiops-"+account); got != want {
			t.Errorf("%s may %s, want %s", account, got, want)
		}
		if got := bound(some, "aiops-"+account); !slices.Equal(got, listed) {
			t.Errorf("%s is bound by %q, want %q", account, got, listed)
		}
		if got := bound(every, "aiops-"+account); !slices.Equal(got, all) {
			t.Errorf("with all namespaces %s is bound by %q, want %q", account, got, all)
		}
	}
	// Whether a node may be cordoned is a value of its own, by default as allNamespaces. Without it there is no right
	// on a node and the action is not offered.
	for name, c := range map[string]struct {
		set   []string
		nodes bool
	}{"some namespaces": {[]string{"namespaces={shop}"}, false}, "and the nodes": {[]string{"namespaces={shop}", "nodes=true"}, true},
		"all namespaces": {[]string{"allNamespaces=true"}, true}, "and no node": {[]string{"allNamespaces=true", "nodes=false"}, false}} {
		args := []string{"--set", "kernel.leases.enabled=true", "--set", "kernel.clusterName=prod"}
		for _, v := range c.set {
			args = append(args, "--set", "kernel.leases."+v)
		}
		got := render(t, h, webhook, args...)
		if bound := bound(got, "aiops-lease-cordon"); c.nodes != slices.Equal(bound, []string{`ClusterRoleBinding <nil> [{"kind":"ServiceAccount","name":"lease-cordon","namespace":"aiops-leases"}]`}) || !c.nodes && len(bound) > 0 {
			t.Errorf("%s: lease-cordon is bound by %q", name, bound)
		}
		if c.nodes {
			if got, want := may(got, "ClusterRole", "aiops-lease-cordon"), `{"apiGroups":[""],"resources":["nodes"],"verbs":["get","patch"]}`; got != want {
				t.Errorf("%s: lease-cordon may %s, want %s", name, got, want)
			}
		}
		for _, r := range got {
			if b, _ := json.Marshal(r); !c.nodes && strings.Contains(string(b), "lease-cordon") {
				t.Errorf("%s: there is %s", name, b)
			}
		}
		patch, _ := charts.At(charts.Named(got, "ConfigMap", "kernel-patch"), "data", "chart.patch.yml").(string)
		if offers := !strings.Contains(patch, "actions: [rollout-restart, scale, rollback-replicaset, delete-pod]"); offers != c.nodes {
			t.Errorf("%s: the executor offers to cordon a node: %v", name, offers)
		}
	}
	if got, want := may(every, "Role", "aiops-lease-issuer"), `{"apiGroups":[""],"resourceNames":["lease-restart","lease-scale","lease-rollback","lease-delete-pod","lease-cordon"],"resources":["serviceaccounts/token"],"verbs":["create"]} `+
		`{"apiGroups":[""],"resources":["secrets"],"verbs":["create","delete"]}`; got != want {
		t.Errorf("the issuer may %s, want %s", got, want)
	}
	if got := bound(some, "aiops-lease-issuer"); len(got) != 1 || !strings.HasPrefix(got[0], "RoleBinding aiops-leases ") {
		t.Errorf("the issuer is bound by %q", got)
	}
	pod, _ := json.Marshal(charts.At(workloads(some)["aiops/kernel"], "spec", "template", "spec"))
	for _, want := range []string{`"mountPath":"/etc/aiops/lease-issuer"`, `"secretName":"aiops-lease-issuer"`} {
		if !strings.Contains(string(pod), want) {
			t.Errorf("the kernel has not %s", want)
		}
	}
	for _, more := range [][]string{{}, {"--set", "kernel.leases.namespaces={shop}", "--set", "kernel.leases.allNamespaces=true"}, {"--set", "kernel.leases.namespaces={shop}", "--set-string", "kernel.leases.nodes=false"}} {
		if _, err := h.Render(t, "aiops", "aiops-backends", webhook, append([]string{"--set", "kernel.image=" + serverImage, "--set", "kernel.leases.enabled=true"}, more...)...); err == nil {
			t.Errorf("the chart renders leases with %q", more)
		}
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
	if len(rows) != 10 {
		t.Errorf("the patch has the rows %v", slices.Collect(maps.Keys(rows)))
	}
	health := func(all []charts.Resource) []byte {
		s, _ := charts.At(charts.Named(all, "Secret", "platform-health"), "stringData", "platform-health").(string)
		b, _ := json.Marshal(s)
		return b[1 : len(b)-1]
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
			delete(config, "tls") // it reads the pairs, which TestTheSecretsOfASite makes
			delete(config, "internalTLS")
			config["listen"].(map[string]any)["edge"] = "127.0.0.1:8082"
		}
		text, _ := json.Marshal(config)
		text = bytes.ReplaceAll(text, []byte("${file:edge-url}"), []byte("https://edge.example.com"))
		text = regexp.MustCompile(`\$\{file:[a-z]+-query-url\}`).ReplaceAll(text, []byte("https://gateway:8443"))
		text = bytes.ReplaceAll(text, []byte("${file:platform-health}"), health(all))
		cfg, err := boot.ParseConfig(id, regexp.MustCompile(`\$\{file:[a-z-]+\}`).ReplaceAll(bytes.ReplaceAll(text, []byte("${file:gateway-ca}"), nil), []byte("x")))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.Plugin.(kernel.Plugin).Decode(cfg); err != nil {
			t.Errorf("the row %s: %v", id, err)
		}
	}
	// The configuration of a tenant keeps the receiver of the operator, whatever form it has.
	for values, want := range map[string]string{webhook: `url: "https://pager.example.org/x?token=t"`, ranges + `platformHealth: {receiver: none}`: "- receiver: nobody",
		ranges + `platformHealth: {receiver: {email: {to: a@example.com, from: b@example.com, smarthost: "smtp.example.com:587"}}}`: `smarthost: "smtp.example.com:587"`} {
		said, _ := charts.At(charts.Named(render(t, h, values), "Secret", "platform-health"), "stringData", "platform-health").(string)
		got, err := oncallproviders.AlertRouter{Ingest: "http://kernel.aiops:8080/v1/ingest/signal-ingest-alert-webhook", Token: "t", PlatformHealth: said, Group: time.Minute, Repeat: 30 * time.Second}.Render()
		if err != nil || !strings.Contains(got, want) {
			t.Errorf("with the receiver %q the configuration of a tenant is %s, %v", said, got, err)
		}
	}
}

func TestTheChartNamesTheDatabaseAndItsRoles(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	all := render(t, h, webhook, "--set", "global.database.name=site_db,global.database.rolePrefix=site_")
	text, _ := charts.At(charts.Named(all, "ConfigMap", "dashboard-ui"), "data", "datasources.yaml").(string)
	var file struct{ Datasources []map[string]any }
	if err := yaml.Unmarshal([]byte(text), &file); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(file.Datasources, func(d map[string]any) bool { return d["name"] == "Kernel" })
	if i < 0 || charts.At(file.Datasources[i], "jsonData", "database") != "site_db" || file.Datasources[i]["user"] != "site_s_reader_login" {
		t.Error("the Kernel data source does not use the database and reader login of the site")
	}
	defaults := render(t, h, webhook)
	text, _ = charts.At(charts.Named(defaults, "ConfigMap", "dashboard-ui"), "data", "datasources.yaml").(string)
	if !strings.Contains(text, "database: 'aiops'\n") || !strings.Contains(text, "user: 'aiops_s_reader_login'\n") {
		t.Errorf("the default database and reader login changed: %s", text)
	}
	rows, old := patch(t, all, "chart.patch.yml"), patch(t, defaults, "chart.patch.yml")
	ids := []string{"sql-postgres", "sql-platform", "durable"}
	for _, id := range ids {
		if _, ok := old[id]; ok {
			t.Errorf("the patch mentions %s with the default prefix", id)
		}
		if !reflect.DeepEqual(rows[id], map[string]any{"id": id, "set": map[string]any{"rolePrefix": "site_"}}) {
			t.Errorf("the patch for %s does not set only rolePrefix", id)
		}
	}
	config := func(all []charts.Resource) map[string]boot.Value {
		t.Helper()
		text, _ := charts.At(charts.Named(all, "ConfigMap", "kernel-patch"), "data", "chart.patch.yml").(string)
		c, warnings, err := boot.Compose(boot.Sources{Profile: "self-host-full", Home: dist.Shipped(), Bundles: dist.Shipped(),
			Patches: []boot.File{{FS: fstest.MapFS{"chart.patch.yml": {Data: []byte(text)}}, Path: "chart.patch.yml"}}}, boot.Options{Server: true})
		if err != nil || len(warnings) > 0 {
			t.Fatalf("the profile takes the patch of the chart with %v %v", err, warnings)
		}
		out := map[string]boot.Value{}
		for _, r := range c.Rows {
			out[r.ID] = r.Config
		}
		return out
	}
	got, want := config(all), config(defaults)
	for _, id := range ids {
		v := want[id]
		i := slices.IndexFunc(v.Map, func(f boot.Field) bool { return f.Key == "rolePrefix" })
		if i < 0 {
			t.Fatalf("the profile has no rolePrefix for %s", id)
		}
		v.Map[i].Value.Str = "site_"
		if !reflect.DeepEqual(got[id], v) {
			t.Errorf("the composed config of %s did not change just its role prefix", id)
		}
	}
	annotation := func(all []charts.Resource) any {
		return charts.At(workloads(all)["aiops/kernel"], "spec", "template", "metadata", "annotations", "aiops/patch")
	}
	if annotation(all) == annotation(defaults) {
		t.Error("a new role prefix does not start the kernel again")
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

// The alert router reads who hears of a dead kernel at a start alone, so another receiver is another pod.
func TestAnotherReceiverStartsTheAlertRouterAgain(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	pod := func(receiver, role string) string {
		b, err := json.Marshal(charts.At(charts.Named(render(t, h, ranges+"platformHealth: {receiver: "+receiver+"}"), "StatefulSet", role), "spec", "template"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	const one, two = `{webhook: {url: "https://pager.example.org/x"}}`, `{webhook: {url: "https://pager.example.org/y"}}`
	none := pod("none", "metrics-store")
	if a, b := pod(one, "metrics-store"), pod(two, "metrics-store"); a == none || a == b || a != pod(one, "metrics-store") {
		t.Error("the pod of metrics-store is the same with another receiver, or another one with the same")
	}
	if pod(one, "profiles-store") != pod("none", "profiles-store") {
		t.Error("the receiver starts profiles-store again")
	}
}

// What a release has no more leaves the ruler with the upgrade: the alert on the page path once the
// kernel exports nothing, where it would fire without end, and every rule when the site wants none.
func TestARuleThatAReleaseDropsLeavesTheRuler(t *testing.T) {
	h, r := charts.New(t, serverChart, packaged...), newRuler(t)
	r.kept["of-the-site"] = []string{"theirs"}
	for _, c := range []struct{ set, want string }{
		{"kernel.telemetryToken=true", "map[aiops-release-host-basics:[host-basics] aiops-release-kubernetes-workload:[kubernetes-workload] aiops-release-platform-page-path:[platform-page-path] of-the-site:[theirs]]"},
		{"kernel.telemetryToken=false", "map[aiops-release-host-basics:[host-basics] aiops-release-kubernetes-workload:[kubernetes-workload] of-the-site:[theirs]]"},
		{"metricsStore.rules=false", "map[of-the-site:[theirs]]"},
	} {
		all := render(t, h, webhook, "--set", c.set)
		if charts.Named(all, "Job", "alert-rules") == nil {
			t.Errorf("%s: nothing hands the rules over", c.set)
			continue
		}
		files := map[string]string{}
		data, _ := charts.At(charts.Named(all, "ConfigMap", "alert-rules"), "data").(map[string]any)
		for name, text := range data {
			files[name] = text.(string)
		}
		if got := r.takes(t, files); got != c.want {
			t.Errorf("with %s the ruler has %s, want %s", c.set, got, c.want)
		}
	}
}

// A store of the site that runs in the same cluster lies in the ranges that the fences leave out, so its
// pods are named, or the chart does not render.
func TestTheFencesLetAStoreOfTheClusterThrough(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	const site = webhook + "objectStore: {bundled: false}\nglobal: {objectStore: {endpoint: \"s3.storage.svc:8080\"}}\n"
	for _, endpoint := range []string{"s3.storage.svc:8080", "s3.storage.svc.cluster.local:443"} {
		if _, err := h.Render(t, "aiops", "aiops-backends", site, "--set", "kernel.image="+serverImage+",global.objectStore.endpoint="+endpoint); err == nil || !strings.Contains(err.Error(), "objectStoreEgress") {
			t.Errorf("the store %s is behind the fence, and the chart says %v", endpoint, err)
		}
	}
	render(t, h, site, "--set", "global.objectStore.endpoint=s3.example.com:443") // which is outside
	fenced := strings.Replace(site, "198.51.100.0/24]", `198.51.100.0/24], objectStoreEgress: [{to: [{namespaceSelector: {matchLabels: {a: storage}}}], ports: [{port: 8080}]}], databaseEgress: [{to: [{namespaceSelector: {matchLabels: {a: database}}}], ports: [{port: 6432}]}]`, 1)
	all := render(t, h, fenced)
	for role, want := range map[string]string{"metrics-store": `{"ports":[{"port":8080}],"to":[{"namespaceSelector":{"matchLabels":{"a":"storage"}}}]}`, "dashboard-ui": `{"ports":[{"port":6432}],"to":[{"namespaceSelector":{"matchLabels":{"a":"database"}}}]}`} {
		if b, _ := json.Marshal(charts.At(charts.Named(all, "NetworkPolicy", role), "spec", "egress")); strings.Count(string(b), want) != 1 || strings.Contains(string(b), map[string]string{"metrics-store": "6432", "dashboard-ui": "8080"}[role]) {
			t.Errorf("%s may reach %s, want %s among it", role, b, want)
		}
	}
}

// notes returns what the chart says after an install with the receiver.
func notes(t *testing.T, h charts.Helm, receiver string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "values.yaml")
	if err := os.WriteFile(file, []byte(ranges+"platformHealth: {receiver: "+receiver+"}"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := h.Run(t, "install", "aiops", h.Chart, "--dry-run=client", "--namespace", "aiops-backends", "-f", file, "--set", "kernel.image="+serverImage)
	if err != nil {
		t.Fatal(err)
	}
	_, out, _ = strings.Cut(out, "\nNOTES:")
	return out
}

// Many webhooks have their token in the path, which no pattern tells from a plain one, so the notes
// ask of every address that stands in the values.
func TestTheNotesAskOfATokenInAnAddress(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	for receiver, asks := range map[string]bool{`{webhook: {url: "https://hooks.example.com/services/T000/B000/IN-THE-PATH"}}`: true, `{webhook: {url: "https://pager.example.org/x?token=t"}}`: false,
		"{secret: aiops-alert-router}": false, `{email: {to: a@example.com, from: b@example.com, smarthost: "smtp.example.com:587"}}`: false} {
		s := notes(t, h, receiver)
		if strings.Contains(s, "address holds a token") != asks || strings.Contains(s, "--platform-health writes the Secret") != strings.Contains(receiver, "webhook") || strings.Contains(s, "IN-THE-PATH") {
			t.Errorf("with %s the notes are\n%s", receiver, s)
		}
	}
}

// A receiver with a password or a token is in a Secret of the site, which secrets.sh writes with the
// routes that the chart writes for the inline form. The notes warn of the inline one.
func TestAReceiverInASecretOfTheSite(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	all := render(t, h, ranges+"platformHealth: {receiver: {secret: aiops-alert-router}}")
	b, _ := json.Marshal(charts.At(charts.Named(all, "StatefulSet", "metrics-store"), "spec", "template", "spec", "volumes"))
	if charts.Named(all, "Secret", "alert-router") != nil || !strings.Contains(string(b), `{"name":"alert-router","secret":{"secretName":"aiops-alert-router"}}`) {
		t.Errorf("Helm writes a receiver too, or metrics-store mounts %s", b)
	}
	if _, err := h.Render(t, "aiops", "aiops-backends", ranges+`platformHealth: {receiver: {secret: a, webhook: {url: "https://pager.example.org/x"}}}`, "--set", "kernel.image="+serverImage); err == nil || !strings.Contains(err.Error(), "whole receiver") {
		t.Errorf("a Secret beside a webhook: %v", err)
	}
	for receiver, warns := range map[string]bool{"{secret: aiops-alert-router}": false, `{webhook: {url: "https://pager.example.org/x"}}`: false, `{webhook: {url: "https://pager.example.org/x?token=t"}}`: true,
		`{email: {to: a@example.com, from: b@example.com, smarthost: "smtp.example.com:587", username: u, password: p}}`: true, `{email: {to: a@example.com, from: b@example.com, smarthost: "smtp.example.com:587"}}`: false} {
		if s := notes(t, h, receiver); strings.Contains(s, "A SECRET OF THE RECEIVER") != warns || !strings.Contains(s, "--renew") {
			t.Errorf("with %s the notes are\n%s", receiver, s)
		}
	}
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl is not installed")
	}
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/mail.yaml", []byte("email_configs: [{to: a@example.com, from: b@example.com, smarthost: \"smtp.example.com:587\", send_resolved: true, auth_username: u, auth_password: \"p\\\"w\"}]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for by, inline := range map[string]string{"https://pager.example.org/x?token=t": `{webhook: {url: "https://pager.example.org/x?token=t"}}`,
		dir + "/mail.yaml": `{email: {to: a@example.com, from: b@example.com, smarthost: "smtp.example.com:587", username: u, password: "p\"w"}}`} {
		out, err := secrets(t, "", "--database", "db.example.com:5432", "--platform-health", by, "--passwords", filepath.Join(t.TempDir(), "p.sql"))
		if err != nil {
			t.Fatal(err)
		}
		var got, want map[string]any
		text, _ := charts.At(charts.Named(render(t, h, ranges+"platformHealth: {receiver: "+inline+"}"), "Secret", "alert-router"), "stringData", "alert-router.yaml").(string)
		if err := errors.Join(yaml.Unmarshal([]byte(secretsOf(t, out)["aiops-backends/aiops-alert-router"]["alert-router.yaml"]), &got), yaml.Unmarshal([]byte(text), &want)); err != nil || want == nil || !reflect.DeepEqual(got, want) {
			t.Errorf("secrets.sh writes the alert router\n%v\nand the chart\n%v, %v", got, want, err)
		}
	}
}

// The kernel reads the receiver too, for the alert router of each tenant, and makes no tenant without it. With
// the receiver in a Secret of the site it mounts that, whose key platform-health secrets.sh writes beside the
// configuration for the alert router.
func TestTheKernelReadsTheReceiverOfASecret(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl is not installed")
	}
	all := render(t, h, ranges+"platformHealth: {receiver: {secret: aiops-alert-router}}")
	b, _ := json.Marshal(charts.At(workloads(all)["aiops/kernel"], "spec", "template", "spec", "volumes"))
	if charts.Named(all, "Secret", "platform-health") != nil || !strings.Contains(string(b), `{"secret":{"items":[{"key":"platform-health","path":"platform-health"}],"name":"aiops-alert-router"}}`) {
		t.Errorf("the chart writes a receiver of its own, or the kernel mounts %s", b)
	}
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/mail.yaml", []byte("email_configs: [{to: a@example.com, from: b@example.com, smarthost: \"smtp.example.com:587\"}]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for by, want := range map[string]string{"https://pager.example.org/x?token=t": `url: "https://pager.example.org/x?token=t"`, dir + "/mail.yaml": `smarthost: "smtp.example.com:587"`} {
		out, err := secrets(t, "", "--database", "db.example.com:5432", "--platform-health", by, "--passwords", filepath.Join(t.TempDir(), "p.sql"))
		if err != nil {
			t.Fatal(err)
		}
		said := secretsOf(t, out)["aiops/aiops-alert-router"]["platform-health"]
		got, err := oncallproviders.AlertRouter{Ingest: "http://kernel.aiops:8080/v1/ingest/signal-ingest-alert-webhook", Token: "t", PlatformHealth: said, Group: time.Minute, Repeat: 30 * time.Second}.Render()
		if err != nil || !strings.Contains(got, want) {
			t.Errorf("with the receiver %q the configuration of a tenant is %s, %v", said, got, err)
		}
	}
}

// The key of the model stands in a Secret of the site. The kernel mounts that one key beside its other references, in each
// profile, and the row of the provider takes it from there. A site that names none has the row as before.
func TestTheKeyOfTheModelIsInASecretOfTheSite(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	reg, _, _, err := dist.Load()
	if err != nil {
		t.Fatal(err)
	}
	const model = "kernel: {model: {url: \"https://models.example.com/v1\", id: m, price: {input: \"0\", cachedInput: \"0\", output: \"0\"}%s}}\n"
	for profile, values := range map[string]string{"self-host-full": webhook, "aiops-only": read(t, serverChart+"/values-aiops-only.yaml")} {
		for key, want := range map[string]string{", apiKey: {secret: aiops-model, key: token}": "${file:model-api-key}", "": "", ", apiKey: null": ""} {
			in := map[string]any{}
			if err := errors.Join(yaml.Unmarshal([]byte(values), &in), yaml.Unmarshal(fmt.Appendf(nil, model, key), &in)); err != nil {
				t.Fatal(err)
			}
			text, err := yaml.Marshal(in)
			if err != nil {
				t.Fatal(err)
			}
			all := render(t, h, string(text))
			volumes, _ := json.Marshal(charts.At(workloads(all)["aiops/kernel"], "spec", "template", "spec", "volumes"))
			if has := strings.Contains(string(volumes), `{"secret":{"items":[{"key":"token","path":"model-api-key"}],"name":"aiops-model"}}`); has != (want != "") || !strings.Contains(string(volumes), `{"secret":{"name":"aiops-kernel"}}`) {
				t.Errorf("%s with %q: the kernel mounts %s", profile, key, volumes)
			}
			config, _ := patch(t, all, "chart.patch.yml")["llm-provider-openai-compatible"]["config"].(map[string]any)
			if got, _ := config["key"].(string); got != want {
				t.Errorf("%s with %q: the key of the row is %q", profile, key, got)
			}
			if want != "" {
				config["key"] = "the-key\n"
			}
			if _, err := reg.Modules["aiops/llm-provider-openai-compatible"].Plugin.(kernel.Plugin).Decode(config); err != nil {
				t.Errorf("%s with %q: the row says %v", profile, key, err)
			}
		}
	}
}

// helm upgrade --reuse-values gives the templates the values of the older release, which lack what is new since.
func TestTheValuesOfAnOlderReleaseRender(t *testing.T) {
	render(t, charts.New(t, serverChart, packaged...), read(t, serverChart+"/values-aiops-only.yaml"), "--set", "global.database=null,kernel.model.apiKey=null")
}

// An issuer or a model behind an authority of the site needs that one in the kernel, whose image has none.
func TestTheAuthoritiesOfASite(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	file := filepath.Join(t.TempDir(), "ca.pem")
	const pem = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"
	if err := os.WriteFile(file, []byte(pem), 0o600); err != nil {
		t.Fatal(err)
	}
	all := render(t, h, webhook, "--set-file", "kernel.authorities="+file)
	if got, _ := charts.At(charts.Named(all, "ConfigMap", "kernel-authorities"), "data", "authorities.pem").(string); got != pem {
		t.Errorf("the chart has the authorities %q", got)
	}
	pod := charts.At(workloads(all)["aiops/kernel"], "spec", "template")
	b, _ := json.Marshal(pod)
	for _, want := range []string{`{"name":"SSL_CERT_DIR","value":"/etc/aiops/authorities"}`, `{"mountPath":"/etc/aiops/authorities","name":"authorities","readOnly":true}`, `{"configMap":{"name":"kernel-authorities"},"name":"authorities"}`, `{"name":"SSL_CERT_FILE","value":"/tmp/authorities.pem"}`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the kernel has no %s: %s", want, b)
		}
	}
	of := func(all []charts.Resource) any {
		return charts.At(workloads(all)["aiops/kernel"], "spec", "template", "metadata", "annotations", "aiops/patch")
	}
	if of(all) == of(render(t, h, webhook)) {
		t.Error("another authority does not start the kernel again, which reads it at a start alone")
	}
	if _, err := h.Render(t, "aiops", "aiops-backends", webhook, "--set", "kernel.image="+serverImage, "--set", "kernel.authorities=ca.pem"); err == nil || !strings.Contains(err.Error(), "kernel.authorities") {
		t.Errorf("a name of a file as the authorities: %v", err)
	}
}

// A probe that opens a connection to a TLS listener and says nothing is an error in the log of the kernel, at
// each time that it asks.
func TestNoProbeBreaksAHandshake(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	for _, c := range charts.At(workloads(render(t, h, webhook))["aiops/kernel"], "spec", "template", "spec", "containers").([]any) {
		for _, probe := range []string{"startupProbe", "readinessProbe", "livenessProbe"} {
			if b, _ := json.Marshal(charts.At(c, probe)); !strings.Contains(string(b), `"port":"public"`) && !strings.Contains(string(b), `"scheme":"HTTPS"`) {
				t.Errorf("%s is %s", probe, b)
			}
		}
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
		"the key of the model itself":      {webhook, "kernel.model.apiKey=hidden", "names a Secret"},
		"half a Secret of the model":       {webhook, "kernel.model.apiKey.secret=aiops-model", "one of the two is missing"},
		"the key of no model":              {webhook, "kernel.model.apiKey.secret=aiops-model,kernel.model.apiKey.key=api-key", "kernel.model.url"},
		"a mirror that one pod passes by":  {webhook, "global.imageRegistry=mirror.example.org", "tracesStore.initContainers"},
		"a database of no major version":   {webhook, "global.database.majorVersion=18.7", "global.database.majorVersion"},
		"a bad database role prefix":       {webhook, "global.database.rolePrefix=site_2_", "global.database.rolePrefix"},
		"an empty database role prefix":    {webhook, "global.database.rolePrefix=", "global.database.rolePrefix"},
		"a long database role prefix":      {webhook, "global.database.rolePrefix=" + strings.Repeat("a", 15) + "_", "global.database.rolePrefix"},
		"a bad database name":              {webhook, "global.database.name=2site", "global.database.name"},
		"a long database name":             {webhook, "global.database.name=" + strings.Repeat("a", 64), "global.database.name"},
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
		if want := fmt.Sprintf(`[{"from":[{"podSelector":{"matchLabels":{"app.kubernetes.io/name":"kernel"}}}],"ports":[{"port":%d}]}]`, port); string(b) != want || len(charts.At(p, "egress").([]any)) != map[bool]int{true: 2, false: 1}[name == "harness-sidecar"] {
			t.Errorf("%s is fenced by %v", name, p)
		}
		if charts.Named(all, "Deployment", name) == nil || charts.Named(all, "Service", name) == nil {
			t.Errorf("%s does not run", name)
		}
	}
	// The process of an external harness reaches the internal listener of the kernel, and only with it that
	// listener has a service and a way in.
	to, _ := json.Marshal(charts.At(charts.Named(all, "NetworkPolicy", "harness-sidecar"), "spec", "egress"))
	in, _ := json.Marshal(charts.At(charts.Named(all, "NetworkPolicy", "kernel"), "spec", "ingress"))
	if !strings.Contains(string(to), `"ports":[{"port":8081}],"to":[{"podSelector":{"matchLabels":{"app.kubernetes.io/name":"kernel"}}}]`) ||
		!strings.Contains(string(in), `{"from":[{"podSelector":{"matchLabels":{"app.kubernetes.io/name":"harness-sidecar"}}}],"ports":[{"port":"internal"}]}`) || charts.Named(all, "Service", "kernel-internal") == nil {
		t.Errorf("the way of harness-sidecar to the kernel is %s and %s", to, in)
	}
	none := render(t, h, webhook)
	if in, _ := json.Marshal(charts.At(charts.Named(none, "NetworkPolicy", "kernel"), "spec", "ingress")); charts.Named(none, "Service", "kernel-internal") != nil || strings.Contains(string(in), "internal") {
		t.Errorf("without the process the internal listener is reached by %s", in)
	}
}

func TestEachChartInTheServerChartHasItsLicence(t *testing.T) {
	charts.CheckPackaged(t, serverChart, packaged...)
}

// secrets runs secrets.sh with in on its standard input.
func secrets(t *testing.T, in string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "sh", append([]string{serverChart + "/secrets.sh"}, args...)...)
	cmd.Stdin = strings.NewReader(in)
	out, err := cmd.Output()
	if ended := (*exec.ExitError)(nil); errors.As(err, &ended) {
		err = fmt.Errorf("%w: %s", err, ended.Stderr)
	}
	return string(out), err
}

// secretsOf returns the Secrets among the manifests, by their namespace and name.
func secretsOf(t *testing.T, manifests string) map[string]map[string]string {
	t.Helper()
	have := map[string]map[string]string{}
	for d := yaml.NewDecoder(strings.NewReader(manifests)); ; {
		var r charts.Resource
		if d.Decode(&r) != nil {
			return have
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
}

// A certificate that ends, or that lacks a name, is made again by the authority that every agent trusts,
// and nothing else of the site changes: no run of the script replaces the key of its database.
func TestTheCertificateOfTheGatewayIsRenewedAlone(t *testing.T) {
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl is not installed")
	}
	dir := t.TempDir()
	first, err := secrets(t, "", "--database", "db.example.com:5432", "--edge-host", "edge.example.com", "--passwords", dir+"/passwords.sql")
	if err != nil {
		t.Fatal(err)
	}
	was, kept := secretsOf(t, first), read(t, dir+"/passwords.sql")
	if out, err := secrets(t, "", "--database", "db.example.com:5432", "--passwords", dir+"/passwords.sql"); err == nil || out != "" || read(t, dir+"/passwords.sql") != kept || !strings.Contains(err.Error(), "--renew") {
		t.Errorf("a second run writes %d bytes over the passwords of a site: %v", len(out), err)
	}
	authority := was["aiops/aiops-authority"]
	encoded := func(k string) string { return base64.StdEncoding.EncodeToString([]byte(authority[k])) }
	applied := `{"apiVersion":"v1","data":{"ca.key":"` + encoded("ca.key") + `","ca.pem":"` + encoded("ca.pem") + `"},"kind":"Secret"}`
	for from, in := range map[string]string{"the file of the first run": first, "kubectl in YAML": "apiVersion: v1\ndata:\n  ca.key: " + encoded("ca.key") + "\n  ca.pem: " + encoded("ca.pem") + "\nkind: Secret\nmetadata:\n  annotations:\n    last-applied: |\n      " + applied + "\n",
		"kubectl in JSON": applied} {
		out, err := secrets(t, in, "--renew", "-", "--edge-host", "edge.example.com", "--edge-host", "192.0.2.9")
		if err != nil {
			t.Errorf("from %s: %v", from, err)
			continue
		}
		now := secretsOf(t, out)
		pair := now["aiops/aiops-gateway-tls"]
		if len(now) != 1 || strings.Count(out, "kind:") != 1 || pair["cert.pem"] == was["aiops/aiops-gateway-tls"]["cert.pem"] || pair["edge-ca.pem"] != authority["ca.pem"] {
			t.Errorf("from %s the script writes %q", from, slices.Collect(maps.Keys(now)))
		}
		pool := x509.NewCertPool()
		pool.AppendCertsFromPEM([]byte(authority["ca.pem"]))
		cert, err := certificate(pair["cert.pem"], pair["key.pem"])
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"gateway", "gateway-replicas", "edge.example.com", "192.0.2.9"} {
			if _, err := cert.Verify(x509.VerifyOptions{Roots: pool, DNSName: name}); err != nil {
				t.Errorf("from %s the certificate at %s: %v", from, name, err)
			}
		}
	}
	for says, args := range map[string][]string{"--edge-host": {"--renew", "-"}, "nothing else": {"--renew", "-", "--edge-host", "a", "--database", "db:1"}, "aiops-authority": {"--renew", "-", "--edge-host", "a"}} {
		if out, err := secrets(t, "kind: Secret\n", args...); err == nil || out != "" || !strings.Contains(err.Error(), says) {
			t.Errorf("secrets.sh %q: %v", args, err)
		}
	}
}

// certificate returns the certificate, which the key has to be of.
func certificate(cert, key string) (*x509.Certificate, error) {
	p, err := tls.X509KeyPair([]byte(cert), []byte(key))
	if err != nil {
		return nil, err
	}
	return x509.ParseCertificate(p.Certificate[0])
}

// secrets.sh writes every Secret and every key that the chart reads, with certificates that name what
// the gateway and the kernel are reached by.
func TestTheSecretsOfASite(t *testing.T) {
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl is not installed")
	}
	dir := t.TempDir()
	run := func(args ...string) (string, error) { return secrets(t, "", args...) }
	out, err := run("--database", "db.example.com:5432", "--edge-host", "edge.example.com", "--edge-host", "192.0.2.7", "--passwords", dir+"/passwords.sql")
	if err != nil {
		t.Fatal(err)
	}
	have := secretsOf(t, out)
	refs := map[string]bool{}
	files := []string{serverChart + "/templates/kernel.yaml"}
	for _, b := range texts(mapping(t, root+"/dist/profiles/self-host-full/profile.yaml")["bundles"]) {
		files = append(files, root+"/dist/bundles/"+b+"/bundle.yaml")
	}
	for _, f := range files {
		for _, ref := range references(read(t, f)) {
			refs[ref] = true
		}
	}
	delete(refs, "telemetry-authorization") // which a running site issues
	delete(refs, "platform-health")         // of a Secret that the chart makes from its values
	delete(refs, "notices-url")             // which --notices writes, for kernel.notices
	delete(refs, "model-api-key")           // of the Secret that kernel.model.apiKey names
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
	for cert, names := range map[string][]string{have["aiops/aiops-gateway-tls"]["cert.pem"]: {"gateway", "gateway-replicas", "gateway.aiops.svc", "edge.example.com", "192.0.2.7"}, kernel["edge-cert"]: {"kernel-edge"}, kernel["internal-cert"]: {"localhost", "127.0.0.1"}} {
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
	if strings.Count(sql, "ALTER ROLE") != 6 || !strings.Contains(sql, strings.TrimPrefix(strings.Split(kernel["sql-runtime-dsn"], "@")[0], "postgres://aiops_s_runtime_login:")) {
		t.Errorf("the statements are %q", regexp.MustCompile(`'[^']*'`).ReplaceAllString(sql, "'…'"))
	}
	for _, args := range [][]string{{}, {"--database", "db", "--passwords", dir + "/x"}, {"--database", "db:1"}, {"--database", "db:1", "--passwords", dir + "/x", "--namespace", "A"}} {
		if out, err := run(args...); err == nil || out != "" {
			t.Errorf("secrets.sh %q wrote %d bytes, %v", args, len(out), err)
		}
	}
	t.Run("database names", func(t *testing.T) {
		const name, prefix, dashboardsDB, dashboardsLogin = "_west_ops", "west2_", "west_dashboard", "user"
		file := filepath.Join(dir, "west.sql")
		cmd := exec.CommandContext(t.Context(), "sh", serverChart+"/secrets.sh", "--database", "db.example.com:5432", "--database-tls", "require", "--passwords", file,
			"--database-name", name, "--role-prefix", prefix, "--dashboards-database", dashboardsDB, "--dashboards-login", dashboardsLogin)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"aiops.bootstrap_role_prefix=" + prefix + "' psql", "-d " + name + " -f bootstrap.sql -f " + file,
			"global:\n  database:\n    name: \"" + name + "\"\n    rolePrefix: \"" + prefix + "\"\n"} {
			if !strings.Contains(stderr.String(), want) {
				t.Errorf("the instructions have no %q", want)
			}
		}
		have := secretsOf(t, string(out))
		kernel, dashboards := have["aiops/aiops-kernel"], have["aiops/aiops-dashboard-ui"]
		sql := read(t, file)
		setsPassword := func(login, password string) bool {
			return password != "" && strings.Contains(sql, fmt.Sprintf("ALTER ROLE %q PASSWORD '%s';\n", login, password))
		}
		checkDSN := func(key, dsn, database, login string) {
			password, userOK := strings.CutPrefix(dsn, "postgres://"+login+":")
			password, dbOK := strings.CutSuffix(password, "@db.example.com:5432/"+database+"?sslmode=require")
			if !userOK || !dbOK || !setsPassword(login, password) {
				t.Errorf("%s does not use %s on %s with the password set in SQL", key, login, database)
			}
		}
		for key, role := range map[string]string{
			"sql-runtime-dsn": "s_runtime_login", "sql-platform-dsn": "s_platform_login",
			"sql-migration-dsn": "s_migration_login", "sql-role-admin-dsn": "s_role_admin",
		} {
			checkDSN(key, kernel[key], name, prefix+role)
		}
		checkDSN("GF_DATABASE_URL", dashboards["GF_DATABASE_URL"], dashboardsDB, dashboardsLogin)
		if !setsPassword(prefix+"s_reader_login", dashboards["kernel-db-password"]) || strings.Count(sql, "ALTER ROLE") != 6 {
			t.Error("the SQL does not set the reader's password or does not have six statements")
		}
	})
	for option, values := range map[string][]string{
		"--database-name":       {"", "7west", "west-ops", strings.Repeat("a", 64)},
		"--role-prefix":         {"", "west", "west_site_", "7west_", strings.Repeat("a", 15) + "_"},
		"--dashboards-database": {"", "7west", "west-ops", strings.Repeat("a", 64)},
		"--dashboards-login":    {"", "7west", "west-ops", strings.Repeat("a", 64)},
	} {
		file := filepath.Join(dir, "refused.sql")
		for _, value := range values {
			if out, err := run("--database", "db:1", "--passwords", file, option, value); err == nil || out != "" || !strings.Contains(err.Error(), option) {
				t.Errorf("secrets.sh with %s %q did not refuse the name before writing manifests", option, value)
			}
		}
		if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("secrets.sh with invalid %s did not leave the passwords file absent: %v", option, err)
		}
		for _, value := range []string{"", "site_"} {
			if out, err := run("--renew", "-", "--edge-host", "edge.example.com", option, value); err == nil || out != "" || !strings.Contains(err.Error(), "nothing else") {
				t.Errorf("secrets.sh allows %s %q with --renew", option, value)
			}
		}
	}
}

// A site with a store of its own for secrets makes each Secret by the table of the install page, which has every key that
// secrets.sh writes and the one that a running site issues, and no other. The page has it that the text of kek-key in the
// file of secrets.sh is a form that the kernel takes.
func TestTheInstallPageListsEverySecret(t *testing.T) {
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl is not installed")
	}
	out, err := secrets(t, "", "--database", "db.example.com:5432", "--passwords", filepath.Join(t.TempDir(), "p.sql"), "--platform-health", "https://pager.example.org/x", "--notices", "https://hooks.example.org/x")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"aiops/aiops-kernel telemetry-authorization": true}
	for secret, data := range secretsOf(t, out) {
		for key := range data {
			want[secret+" "+key] = true
		}
	}
	got, name := map[string]bool{}, regexp.MustCompile("`([^`]+)`")
	for _, line := range strings.Split(read(t, root+"/docs/install/self-host-full.md"), "\n") {
		cells := strings.Split(line, "|")
		if !strings.HasPrefix(line, "| `aiops-") || len(cells) != 7 {
			continue
		}
		where := name.FindAllStringSubmatch(cells[1], -1) // the Secret, then its namespaces
		for _, ns := range where[1:] {
			for _, key := range name.FindAllStringSubmatch(cells[2], -1) {
				got[ns[1]+"/"+where[0][1]+" "+key[1]] = true
			}
		}
	}
	if !maps.Equal(got, want) {
		t.Errorf("the page lists\n%q\nand the chart reads\n%q", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
	}
	reg, _, _, err := dist.Load()
	if err != nil {
		t.Fatal(err)
	}
	text := base64.StdEncoding.EncodeToString([]byte(secretsOf(t, out)["aiops/aiops-kernel"]["kek-key"]))
	if _, err := reg.Modules["aiops/kek-local-file"].Plugin.(kernel.Plugin).Decode(map[string]any{"key": text}); err != nil {
		t.Errorf("the text of kek-key: %v", err)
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
	out := t.TempDir()
	run := releaseChartPackager(t, out)
	if s, err := run("registry.example.com/aiops/aiops:0.1.0"); err == nil || !strings.Contains(s, "by digest") {
		t.Errorf("a release image by its tag: %v: %s", err, s)
	}
	if s, err := run(serverImage); err != nil {
		t.Fatalf("%v: %s", err, s)
	}
	version := func(chart string) string {
		var m struct{ Version string }
		if err := yaml.Unmarshal([]byte(read(t, chart+"/Chart.yaml")), &m); err != nil || m.Version == "" {
			t.Fatalf("%s has no chart version: %v", chart, err)
		}
		return m.Version
	}
	serverVersion, agentVersion := version(serverChart), version(agentChart)
	serverArchive, agentArchive := "aiops-"+serverVersion+".tgz", "aiops-agent-"+agentVersion+".tgz"
	h.Chart = filepath.Join(out, serverArchive)
	all, err := h.Render(t, "aiops", "aiops-backends", webhook)
	if err != nil {
		t.Fatal(err)
	}
	if got := charts.At(charts.At(charts.Named(all, "Deployment", "kernel"), "spec", "template", "spec", "containers").([]any)[0], "image"); got != serverImage {
		t.Errorf("the archive runs %v", got)
	}
	// Helm unpacks the charts that it packages, with every file as it was.
	for archive, want := range map[string][]string{serverArchive: {"aiops/THIRD_PARTY_LICENSES/SOURCES", "aiops/secrets.sh", "aiops/connect.sh", "aiops/values-aiops-only.yaml", "aiops/charts/loki/charts/rollout-operator/Chart.yaml",
		"aiops/charts/tempo/Chart.yaml", "aiops/charts/grafana/Chart.yaml"}, agentArchive: {"aiops-agent/THIRD_PARTY_LICENSES/Apache-2.0-LICENSE", "aiops-agent/values.schema.json", "aiops-agent/charts/k8s-monitoring/Chart.yaml"}} {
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
	t.Run("Helm reads the chart from an OCI registry", func(t *testing.T) {
		reg := ocitest.New(t, ocitest.Options{})
		goBin := filepath.Join(t.TempDir(), "release")
		cmd := exec.CommandContext(t.Context(), "go", "build", "-o", goBin, "./tools/release")
		cmd.Dir = root
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("release command: %v\n%s", err, b)
		}
		repo, layout := reg.Host+"/charts/aiops", filepath.Join(t.TempDir(), "layout")
		for _, args := range [][]string{{"chart", h.Chart, layout, reg.Host}, {"push", "v" + serverVersion, layout + ":" + serverVersion, repo}} {
			cmd := exec.CommandContext(t.Context(), goBin, args...)
			cmd.Env = append(os.Environ(), "REGISTRY_PLAIN_HTTP=1", "REGISTRY_USER=", "REGISTRY_PASSWORD=")
			if b, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("release %s: %v\n%s", args[0], err, b)
			}
		}
		minor := serverVersion[:strings.LastIndexByte(serverVersion, '.')]
		for _, more := range [][]string{nil, {"--version", "~" + minor + ".0"}} {
			b, err := h.Run(t, append([]string{"show", "chart", "oci://" + repo, "--plain-http"}, more...)...)
			if err != nil {
				t.Fatalf("helm show chart %v: %v", more, err)
			}
			var m struct{ Name, Version string }
			if err := yaml.Unmarshal([]byte(b), &m); err != nil || m.Name != "aiops" || m.Version != serverVersion {
				t.Errorf("helm show chart %v: %v\n%s", more, err, b)
			}
		}
	})
}

// An uninstall leaves the volumes of the site, those of the packaged charts too, and the notes say so with a
// label that each of them has.
func TestTheNotesSayWhatAnUninstallLeaves(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	keeps := map[string]bool{} // the namespaces with a volume
	for _, o := range render(t, h, webhook) {
		claims, labels := charts.At(o, "spec", "volumeClaimTemplates"), charts.At(o, "spec", "selector", "matchLabels")
		if o["kind"] == "PersistentVolumeClaim" {
			claims, labels = o["spec"], charts.At(o, "metadata", "labels")
			if charts.At(o, "metadata", "annotations", "helm.sh/resource-policy") != "keep" {
				t.Errorf("an uninstall deletes the volume %v", charts.At(o, "metadata", "name"))
			}
		}
		if claims == nil {
			continue
		}
		name := charts.At(o, "metadata", "name")
		if charts.At(o, "spec", "persistentVolumeClaimRetentionPolicy", "whenDeleted") == "Delete" {
			t.Errorf("an uninstall deletes the volumes of %v", name)
		}
		if of, _ := labels.(map[string]any); of["app.kubernetes.io/instance"] != "aiops" {
			t.Errorf("the volumes of %v have the labels %v", name, labels)
		}
		keeps[fmt.Sprint(cmp.Or(charts.At(o, "metadata", "namespace"), any("aiops-backends")))] = true
	}
	if len(keeps) != 2 {
		t.Errorf("the volumes are in %v, want those of the kernel and of the stores", keeps)
	}
	said := notes(t, h, `{webhook: {url: "https://pager.example.org/x"}}`)
	for ns := range keeps {
		if !strings.Contains(said, "kubectl get persistentvolumeclaims -n "+ns+" -l app.kubernetes.io/instance=aiops\n") {
			t.Errorf("the notes do not name the volumes in %s:\n%s", ns, said)
		}
	}
}
