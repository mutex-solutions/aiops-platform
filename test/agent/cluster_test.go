// SPDX-License-Identifier: Apache-2.0

package agent_test

import (
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
)

var update = flag.Bool("update", false, "write the golden files")

const gatewayURL, clusterName = "https://edge.example.com", "prod-east"

// clusterPoint is one point of the features of a cluster: a bit of On for each key, and a tier.
type clusterPoint struct {
	On   int
	Tier string
}

var clusterKeys = []string{"hostMetrics", "hostLogs", "otlpReceiver", "ebpfTraces", "ebpfProfiles"}

func (p clusterPoint) String() string {
	out := p.Tier
	for i, k := range clusterKeys {
		if p.On>>i&1 == 1 {
			out += " " + k
		}
	}
	return out
}

// document states every key. A profile below tier A has to be asked for twice.
func (p clusterPoint) document() string {
	f := map[string]any{}
	for i, k := range clusterKeys {
		f[k] = map[string]any{"enabled": p.On>>i&1 == 1}
	}
	f["ebpfProfiles"].(map[string]any)["optIn"] = true
	b, _ := json.Marshal(map[string]any{"apiVersion": "aiops/v1", "kind": "AgentFeatures", "metadata": map[string]any{"name": "point"}, "features": f})
	return string(b)
}

// clusterValues renders the values of p, or of no document at all for nil.
func clusterValues(t testing.TB, p *clusterPoint, more ...string) result {
	t.Helper()
	args := append([]string{"agent", "render", "--profile", "agent-k8s", "--edge-url", gatewayURL, "--cluster", clusterName}, more...)
	if p != nil {
		args = append(args, "--tier", p.Tier, "-f", write(t, "features.json", p.document(), 0o600))
	}
	r := ctl(t, args...)
	if r.code != 0 {
		t.Fatalf("%v: exit %d: %s", p, r.code, r.err)
	}
	return r
}

// golden compares text with testdata/cluster/name, which -update writes.
func golden(t testing.TB, name, text string) {
	t.Helper()
	file := filepath.Join("testdata", "cluster", name)
	if *update {
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if want, err := os.ReadFile(file); err != nil || string(want) != text {
		t.Errorf("%s is not what is rendered (go test -update writes it; %v):\n%s", file, err, text)
	}
}

// The generator owns the block k8s-monitoring of the values (ADR-005 decision 6): every point of the
// features of a cluster on each tier gives the values whose digest the golden file holds, and two of
// them, the archive's own and the one with everything, stand there in full.
func TestTheValuesOfEveryPointOfACluster(t *testing.T) {
	r := clusterValues(t, nil)
	golden(t, "default.yaml", r.out)
	if !strings.Contains(r.err, "left out: ebpfTraces") {
		t.Errorf("without a tier the render does not say what tier C leaves out: %s", r.err)
	}
	golden(t, "all.yaml", clusterValues(t, &clusterPoint{31, "A"}).out)
	var sums strings.Builder
	for _, tier := range []string{"A", "B", "C"} {
		for on := range 1 << len(clusterKeys) {
			p := clusterPoint{on, tier}
			text := clusterValues(t, &p).out
			fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256([]byte(text)), p)
			if _, err := boot.ParseConfig("values", []byte(strings.ReplaceAll(text, "$", "§"))); err != nil {
				t.Errorf("%s: %v", p, err)
			}
			for _, bad := range []string{"client_secret:", "remoteConfig", "privileged: true"} {
				if strings.Contains(text, bad) {
					t.Errorf("%s: the values hold %q", p, bad)
				}
			}
			if ebpf := strings.Contains(text, "hostPID"); ebpf != (tier != "C" && on>>3 != 0) {
				t.Errorf("%s: a privileged collector: %v", p, ebpf)
			}
		}
	}
	golden(t, "points.sum", sums.String())
}

func TestTheValuesOfAClusterRefuse(t *testing.T) {
	for args, says := range map[string]string{
		"--cluster prod": "https address",
		"--edge-url http://edge.example.com --cluster prod":                 "https address",
		"--edge-url https://edge.example.com":                               "name of a cluster",
		"--edge-url https://edge.example.com --cluster Prod":                "name of a cluster",
		"--edge-url https://edge.example.com --cluster prod --os windows":   "of a host",
		"--edge-url https://edge.example.com --cluster prod --facts /a.env": "of a host",
	} {
		if r := ctl(t, append([]string{"agent", "render", "--profile", "agent-k8s"}, strings.Fields(args)...)...); r.code != 2 || !strings.Contains(r.err, says) || r.out != "" {
			t.Errorf("%s: exit %d: %s", args, r.code, r.err)
		}
	}
	if r := ctl(t, "agent", "render", "--tier", "A", "--cluster", "prod"); r.code != 2 || !strings.Contains(r.err, "--profile agent-k8s") {
		t.Errorf("a cluster for a host: exit %d: %s", r.code, r.err)
	}
}

// The home that the Job of the agent chart mounts gives aiopsctl the command, and its patch reaches
// the row: the command gets as far as the service account of a pod, which this test has none of.
func TestTheHomeOfTheEnrolJob(t *testing.T) {
	home := t.TempDir()
	for name, text := range map[string]string{"profiles/cli/profile.yaml": "bundles: [aiops-core, aiops-cli, aiops-stack-cli]\n",
		"profiles/cli/aiops.patch.yml": "- {id: command-cluster, config: {caFile: " + home + "/ca.pem, account: " + home + "/none}}\n", "ca.pem": ""} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(home, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, name), []byte(text), 0o444); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"profiles/cli", "profiles", "."} { // the volume is read-only
		if err := os.Chmod(filepath.Join(home, d), 0o555); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_ = os.Chmod(home, 0o755)
		_ = os.Chmod(home+"/profiles", 0o755)
		_ = os.Chmod(home+"/profiles/cli", 0o755)
	})
	r := ctlOf(t, []string{"AIOPS_HOME=" + home}, "agent", "cluster", "enrol", "--edge-url="+gatewayURL, "--cluster="+clusterName, "--pods=9")
	if r.code != 1 || !strings.Contains(r.err, home+"/none/namespace") {
		t.Errorf("exit %d: %s", r.code, r.err)
	}
}
