// SPDX-License-Identifier: Apache-2.0

package agent_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	ebpfprofiles "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-ebpf-profiles"
	ebpftraces "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-ebpf-traces"
	hostlogs "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-host-logs"
	hostmetrics "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-host-metrics"
	otlpreceiver "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-otlp-receiver"
	fleettemplatesfake "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/test/internal/charts"
)

const (
	root       = "../.."
	agentChart = root + "/agent/chart/aiops-agent"
	ctlImage   = "registry.example.com/aiops/aiopsctl@sha256:1111111111111111111111111111111111111111111111111111111111111111"
	mark       = "# --- below: "
)

// text reads a file of the tree.
func text(t testing.TB, file string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// kept compares file, one that the chart ships, with want, which -update writes.
func kept(t testing.TB, file, want string) {
	t.Helper()
	if *update {
		if err := os.WriteFile(file, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != want {
		t.Errorf("%s is not what is generated (go test ./test/agent -update writes it; %v)", file, err)
	}
}

// The values of the chart are its own part and the rendering of the default document for a site
// that has no address, which the chart refuses to install (ADR-005 decision 5).
func TestTheArchiveHoldsTheRenderingOfTheDefaultDocument(t *testing.T) {
	r := ctl(t, "agent", "render", "--profile", "agent-k8s", "--edge-url", "https://gateway.invalid", "--cluster", "unnamed")
	if r.code != 0 {
		t.Fatal(r.err)
	}
	head := text(t, agentChart+"/values.head.yaml")
	if !strings.Contains(head, mark) {
		t.Fatal("the part of the chart has no mark")
	}
	kept(t, agentChart+"/values.yaml", head+r.out)
}

// The schema of the block features is that of the generator, from the same JSON Schema as each
// template registers (04-c3-agent-fleet-gateway.md section 2.4).
func TestTheSchemaOfTheFeaturesIsThatOfTheTemplates(t *testing.T) {
	rec, p := fleettemplatesfake.New()
	kerneltest.Mount(kerneltest.New(t), p, hostmetrics.Plugin, hostlogs.Plugin, otlpreceiver.Plugin, ebpftraces.Plugin, ebpfprofiles.Plugin)
	features := map[string]any{}
	for _, name := range []string{"host-metrics", "host-logs", "otlp-receiver", "ebpf-traces", "ebpf-profiles"} {
		s, _, ok := rec.Contribution(name)
		if !ok {
			t.Fatalf("no template %s", name)
		}
		block := map[string]any{"type": "object", "additionalProperties": false}
		if s.Fields != nil {
			if err := json.Unmarshal(s.Fields, &block); err != nil {
				t.Fatal(err)
			}
		}
		props, _ := block["properties"].(map[string]any)
		if props == nil {
			props = map[string]any{}
		}
		props["enabled"] = map[string]any{"type": "boolean"}
		if s.OptIn {
			props["optIn"] = map[string]any{"type": "boolean"}
		}
		block["properties"], block["required"] = props, slices.Sorted(maps.Keys(props))
		features[s.Feature] = block
	}
	var schema map[string]any
	if err := json.Unmarshal([]byte(text(t, agentChart+"/values.schema.json")), &schema); err != nil {
		t.Fatal(err)
	}
	schema["properties"].(map[string]any)["features"] = map[string]any{"type": "object", "additionalProperties": false, "properties": features,
		"description": "The resolved features document. aiopsctl agent render writes it with every default, and its digest beside it."}
	b, err := json.MarshalIndent(schema, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	kept(t, agentChart+"/values.schema.json", string(b)+"\n")
}

// Every point of the features gives a chart that renders, and the configuration of each of its
// collectors is one that the pinned agent takes (ADR-005, "What the chart run confirms"). With no
// AIOPS_AGENT_BIN the configurations are rendered and not judged.
func TestEveryPointOfAClusterRenders(t *testing.T) {
	h := charts.New(t, agentChart, "k8s-monitoring-4.6.0.tgz")
	agent := os.Getenv("AIOPS_AGENT_BIN")
	seen, configs := map[string]bool{}, map[string]string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, max(2, runtime.GOMAXPROCS(0)))
	point := func(p, values string) {
		_, upstream, _ := strings.Cut(values, "k8s-monitoring:")
		if seen[upstream] {
			return
		}
		seen[upstream] = true
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			all, err := h.Render(t, "aiops-agent", "telemetry", values, "--set", "ctl.image="+ctlImage)
			if err != nil {
				t.Errorf("%s: %v", p, err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			for _, r := range all {
				if c, ok := charts.At(r, "data", "config.alloy").(string); ok {
					configs[c] = fmt.Sprint(p, ": ", charts.At(r, "metadata", "name"))
				}
			}
		})
	}
	for _, tier := range []string{"A", "C"} { // B gives the values of A, but for a field of a template
		for on := range 1 << len(clusterKeys) {
			p := clusterPoint{on, tier}
			point(p.String(), clusterValues(t, &p).out)
		}
	}
	// Without the journal a node ships the change evidence alone, by a stage of its own.
	evidence := clusterValues(t, nil, "-f", write(t, "features.json", `{"apiVersion": "aiops/v1", "kind": "AgentFeatures", "metadata": {"name": "point"}, "features": {"hostLogs": {"enabled": true, "journal": false}}}`, 0o600)).out
	if !strings.Contains(evidence, "no_change_evidence") {
		t.Errorf("with no journal nothing drops what is no change evidence:\n%s", evidence)
	}
	point("hostLogs without the journal", evidence)
	wg.Wait()
	if len(seen) != 33 || len(configs) < 5 {
		t.Errorf("%d points gave %d configurations", len(seen), len(configs))
	}
	if agent == "" {
		t.Logf("no AIOPS_AGENT_BIN: %d configurations are not judged", len(configs))
		return
	}
	for c, where := range configs {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			file := write(t, "config.alloy", c, 0o600)
			cmd := exec.CommandContext(t.Context(), agent, "validate", file)
			cmd.Env = []string{"HOME=" + t.TempDir(), "AIOPS_EDGE_URL=" + gatewayURL, "AIOPS_AGENT_ID=acme.a", "HOSTNAME=node-1", "NODE_NAME=node-1", "AIOPS_POD=p", "AIOPS_NAMESPACE=n"}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("%s: the agent refuses it: %v\n%s\n%s", where, err, out, c)
			}
		})
	}
	wg.Wait()
	t.Logf("%d configurations of %d points", len(configs), len(seen))
}

// What the chart holds of ours: the job runs before the collectors, with an account that reaches
// the Secret of the client alone, and every image is a digest of the register.
func TestTheAgentChart(t *testing.T) {
	h := charts.New(t, agentChart, "k8s-monitoring-4.6.0.tgz")
	if out, err := h.Run(t, "lint", h.Chart, "-f", write(t, "values.yaml", clusterValues(t, nil).out, 0o600), "--set", "ctl.image="+ctlImage); err != nil {
		t.Errorf("helm lint: %v\n%s", err, out)
	}
	all, err := h.Render(t, "aiops-agent", "telemetry", clusterValues(t, &clusterPoint{31, "A"}).out, "--set", "ctl.image="+ctlImage, "--set", "enrol.tokenSecret=bootstrap,enrol.rotation=2027-01,enrol.pods=9")
	if err != nil {
		t.Fatal(err)
	}
	job := charts.Named(all, "Job", "aiops-agent-enrol")
	hook, _ := charts.At(job, "metadata", "annotations", "helm.sh/hook").(string)
	pod := charts.At(job, "spec", "template", "spec")
	container := charts.At(pod, "containers").([]any)[0]
	want := []any{"agent", "cluster", "enrol", "--edge-url=" + gatewayURL, "--cluster=" + clusterName, "--pods=9", "--token-file=/run/aiops/bootstrap/token", "--rotation=2027-01"}
	if hook != "pre-install,pre-upgrade" || charts.At(container, "image") != ctlImage || fmt.Sprint(charts.At(container, "args")) != fmt.Sprint(want) {
		t.Errorf("the job is a hook %q of %v with %v, want %v", hook, charts.At(container, "image"), charts.At(container, "args"), want)
	}
	if fmt.Sprint(charts.At(charts.Named(all, "Role", "aiops-agent-enrol"), "rules")) != fmt.Sprint([]any{
		map[string]any{"apiGroups": []any{""}, "resources": []any{"secrets"}, "verbs": []any{"create"}},
		map[string]any{"apiGroups": []any{""}, "resources": []any{"secrets"}, "resourceNames": []any{"aiops-agent-client"}, "verbs": []any{"get", "update"}}}) {
		t.Errorf("the account of the job may %v", charts.At(charts.Named(all, "Role", "aiops-agent-enrol"), "rules"))
	}
	for _, r := range all {
		if r["kind"] == "Secret" {
			t.Errorf("Helm would own the Secret %v", charts.At(r, "metadata", "name"))
		}
	}
	// The collectors: the client as a directory and never by subPath, no checksum of the Secret.
	collectors := 0
	for _, r := range all {
		if r["kind"] != "Alloy" {
			continue
		}
		collectors++
		if charts.At(r, "spec", "alloy", "enableReporting") != false {
			t.Errorf("the collector %v sends usage reports to the vendor of the agent", charts.At(r, "metadata", "name"))
		}
		b, _ := json.Marshal(r)
		if !strings.Contains(string(b), `"mountPath":"/etc/aiops-agent/client"`) || strings.Contains(string(b), "subPath") || strings.Contains(string(b), "checksum") || strings.Contains(string(b), `"privileged":true`) {
			t.Errorf("the collector %v is %s", charts.At(r, "metadata", "name"), b)
		}
	}
	if collectors != 4 {
		t.Errorf("%d collectors, want the four", collectors)
	}
	charts.CheckImages(t, all, ctlImage)
	if charts.Named(all, "CronJob", "aiops-agent-findings") != nil {
		t.Error("findings are pushed with no scanner")
	}
	all, err = h.Render(t, "aiops-agent", "telemetry", clusterValues(t, nil).out, "--set", "ctl.image="+ctlImage, "--set", "findings.scanner=kyverno,findings.url=https://aiops.example.com/v1/ingest/policyreport,findings.tokenSecret=ingest")
	if err != nil {
		t.Fatal(err)
	}
	if charts.Named(all, "CronJob", "aiops-agent-findings") == nil {
		t.Error("a scanner is named and nothing pushes")
	}
	const patch, trusts = "aiops.patch.yml", "caFile: /etc/aiops/ca.pem"
	files := func(all []charts.Resource) string {
		return fmt.Sprint(charts.At(charts.Named(all, "ConfigMap", "aiops-agent-findings"), "data"), charts.At(charts.Named(all, "CronJob", "aiops-agent-findings"), "spec"))
	}
	if got := files(all); strings.Contains(got, trusts) || strings.Contains(got, "ca.pem") || !strings.Contains(got, patch) {
		t.Errorf("with no authority of the site the push has %s", got)
	}
	all, err = h.Render(t, "aiops-agent", "telemetry", clusterValues(t, nil).out, "--set", "ctl.image="+ctlImage, "--set", "findings.scanner=kyverno,findings.url=https://aiops.example.com/v1/ingest/policyreport,findings.tokenSecret=ingest,findings.ca=the-authority")
	if err != nil {
		t.Fatal(err)
	}
	if got := files(all); !strings.Contains(got, trusts) || !strings.Contains(got, "ca.pem:the-authority") || !strings.Contains(got, "key:ca.pem path:ca.pem") {
		t.Errorf("with the authority of the site the push has %s", got)
	}
	for _, rule := range charts.At(charts.Named(all, "ClusterRole", "aiops-agent-findings-telemetry"), "rules").([]any) {
		if fmt.Sprint(charts.At(rule, "verbs")) != "[list]" || strings.Contains(fmt.Sprint(rule), "secret") {
			t.Errorf("the push may %v", rule)
		}
	}
}

// Which accounts of the chart reach a Secret, or every resource: the operator of the packaged chart
// alone, which ADR-005 decision 12 and the notes name. The enrolment has a Role for its own Secret.
func TestWhoReadsTheSecretsOfTheCluster(t *testing.T) {
	h := charts.New(t, agentChart, "k8s-monitoring-4.6.0.tgz")
	all, err := h.Render(t, "aiops-agent", "telemetry", clusterValues(t, &clusterPoint{31, "A"}).out, "--set", "ctl.image="+ctlImage,
		"--set", "findings.scanner=kyverno,findings.url=https://aiops.example.com/v1/ingest/policyreport,findings.tokenSecret=ingest")
	if err != nil {
		t.Fatal(err)
	}
	seen, wide := 0, map[string]bool{}
	for _, r := range all {
		if r["kind"] != "ClusterRole" {
			continue
		}
		seen++
		rules, _ := charts.At(r, "rules").([]any)
		for _, rule := range rules {
			what := fmt.Sprint(charts.At(rule, "resources"), charts.At(rule, "verbs"), charts.At(rule, "apiGroups"))
			if strings.Contains(what, "secrets") || strings.Contains(what, "*") || strings.Contains(what, "escalate") || strings.Contains(what, "bind ") || strings.Contains(what, "impersonate") {
				wide[fmt.Sprint(charts.At(r, "metadata", "name"))] = true
			}
		}
	}
	if got := slices.Sorted(maps.Keys(wide)); seen < 4 || !slices.Equal(got, []string{"aiops-agent-alloy-operator"}) {
		t.Errorf("of %d cluster roles %q reach a Secret or more, want that of the operator alone", seen, got)
	}
	if !strings.Contains(text(t, agentChart+"/templates/NOTES.txt"), "administrator of this cluster") {
		t.Error("the notes do not say what the operator may")
	}
}

func TestTheAgentChartRefuses(t *testing.T) {
	h := charts.New(t, agentChart, "k8s-monitoring-4.6.0.tgz")
	good := clusterValues(t, nil).out
	for name, c := range map[string]struct {
		values string
		set    string
		says   string
	}{
		"the archive's own values":     {text(t, agentChart+"/values.yaml"), "", "agent render"},
		"features that were edited":    {strings.Replace(good, "journal: true", "journal: false", 1), "", "features was edited"},
		"a feature that nobody has":    {strings.Replace(good, "features:\n", "features:\n  sensor: {enabled: true}\n", 1), "", "sensor"},
		"a token address of elsewhere": {good, "k8s-monitoring.destinations.logs.auth.oauth2.tokenURL=https://other.example.com/oauth2/token", "destinations.logs"},
		"another edge":                 {good, "edgeUrl=https://other.example.com", "tokenURL"},
		"an image by its tag":          {good, "ctl.image=registry.example.com/aiopsctl:0.1.0", "ctl.image"},
		"two bootstrap tokens":         {good, "enrol.token=a,enrol.tokenSecret=b", "give one"},
		"a scanner with no address":    {good, "findings.scanner=kyverno", "findings.url"},
	} {
		if _, err := h.Render(t, "aiops-agent", "telemetry", c.values, "--set", "ctl.image="+ctlImage, "--set", c.set); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want a refusal with %q", name, err, c.says)
		}
	}
	// With Helm alone: the archive's values, the address of the site and the name of the cluster.
	set := "edgeUrl=" + gatewayURL + ",k8s-monitoring.cluster.name=" + clusterName + ",enrol.tokenSecret=bootstrap"
	for _, d := range []string{"metrics", "logs", "traces", "profiles"} {
		set += ",k8s-monitoring.destinations." + d + ".auth.oauth2.tokenURL=" + gatewayURL + "/oauth2/token"
	}
	if _, err := h.Render(t, "aiops-agent", "telemetry", text(t, agentChart+"/values.yaml"), "--set", "ctl.image="+ctlImage, "--set", set); err != nil {
		t.Errorf("an install with Helm alone: %v", err)
	}
}

// Each chart in the archive, the disabled ones too, has a register entry at its version, and the
// archive of ours a licence text and a line of source for it (08-profiles-roadmap-adrs.md §5.1 L6).
func TestEachPackagedChartHasItsLicence(t *testing.T) {
	charts.CheckPackaged(t, agentChart, "k8s-monitoring-4.6.0.tgz")
}
