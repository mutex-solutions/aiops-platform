// SPDX-License-Identifier: Apache-2.0

package agent_test

import (
	"bytes"
	"cmp"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/aiopsctl"
	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
)

// result is one run of aiopsctl.
type result struct {
	code     int
	out, err string
}

// buffer is a stream that the launcher and a command write to at the same time.
type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// ctl runs aiopsctl as a release does, on a machine with no home and an empty environment.
func ctl(t testing.TB, args ...string) result {
	t.Helper()
	return ctlOf(t, nil, args...)
}

// ctlOf is ctl in the environment env.
func ctlOf(t testing.TB, env []string, args ...string) result {
	t.Helper()
	reg, signed, lim, err := dist.Load()
	if err != nil {
		t.Fatal(err)
	}
	var out, errw buffer
	code := aiopsctl.Run(t.Context(), args, aiopsctl.Process{In: strings.NewReader(""), Out: &out, Err: &errw, Environ: env, Dir: "/", Files: os.DirFS("/")},
		aiopsctl.Distribution{Registry: reg, Signed: signed, Release: &boot.Release{KeyID: "test-release"}, Limits: lim, Shipped: dist.Shipped()})
	return result{code, out.String(), errw.String()}
}

func write(t testing.TB, name, text string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
	return p
}

// architecture is the document of 04-c3-agent-fleet-gateway.md section 2.4, as it stands there.
const architecture = `apiVersion: aiops/v1
kind: AgentFeatures
metadata:
  name: prod-linux
  matchers: ['env="prod"']   # Alertmanager syntax over agent attributes; empty means the whole tenant
  priority: 10               # higher wins per feature key; a feature block is replaced, never deep-merged
features:
  hostMetrics:     { enabled: true }
  hostLogs:        { enabled: true, journal: true, files: ["/var/log/app/*.log"] }
  otlpReceiver:    { enabled: true }
  ebpfTraces:      { enabled: true }
  ebpfProfiles:    { enabled: false }
`

// agent render runs the profile agent-host in the process of aiopsctl, with no home, no
// environment and no database, and prints what the composer of a fleet serves for the same
// document (00-decisions.md section 6.3; 04-c3-agent-fleet-gateway.md section 2.4). The profile
// holds the seven rows of agent-base, and none of them names a key of a store.
func TestRenderNeedsNoDatabase(t *testing.T) {
	doc := write(t, "features.yaml", architecture, 0o600)
	want := compose(t, registry(t), "A", "linux", map[string]map[string]any{"hostMetrics": {"enabled": true}, "otlpReceiver": {"enabled": true}, "ebpfTraces": {"enabled": true},
		"hostLogs": {"enabled": true, "journal": true, "files": []any{"/var/log/app/*.log"}}, "ebpfProfiles": {"enabled": false}})
	if r := ctl(t, "agent", "render", "-f", doc, "--tier", "A", "--os", "linux"); r.code != 0 || r.out != want || strings.Contains(r.err, "warning: ") {
		t.Errorf("exit %d, stderr:\n%s\nstdout:\n%s\nwant:\n%s", r.code, r.err, r.out, want)
	}

	reg, _, _, err := dist.Load()
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := boot.Compose(boot.Sources{Profile: "agent-host", Home: dist.Shipped(), Bundles: dist.Shipped()}, boot.Options{Server: true, Modules: reg.Modules})
	if err != nil {
		t.Fatal(err)
	}
	var rows []string
	for _, r := range c.Rows {
		rows = append(rows, r.ID)
		m := reg.Modules[r.Plugin]
		for _, k := range slices.Concat(m.Needs, m.Provides) {
			if !slices.Contains([]string{fleettemplates.Key.Name(), "logger"}, k) {
				t.Errorf("the row %s names the key %s", r.ID, k)
			}
		}
	}
	if want := []string{"fleet-composer", "fleet-template-ebpf-profiles", "fleet-template-ebpf-traces", "fleet-template-host-logs", "fleet-template-host-metrics",
		"fleet-template-otlp-receiver", "fleet-template-self-monitoring"}; !slices.Equal(slices.Sorted(slices.Values(rows)), want) {
		t.Errorf("the rows are %v, want %v", rows, want)
	}
}

// The site layer of a home is written for its processes. A pillar in it, a group row over keys that
// they serve (05-c3-pillars.md section 2.1), holds up no agent: it is left out and named, and what
// the layer sets on a row of the profile applies.
func TestRenderLeavesOutTheRowsOfTheSite(t *testing.T) {
	site := write(t, "aiops.patch.yml", "- insert:\n    - {id: pillar-own, plugin: core:group, inject: [sql], roles: [api, worker], config: []}\n- {id: fleet-template-ebpf-traces, enabled: false}\n", 0o600)
	r := ctlOf(t, []string{"AIOPS_HOME=" + filepath.Dir(site)}, "agent", "render", "--tier", "A")
	if got := blocks(r.out); r.code != 0 || !slices.Equal(got, []string{"host_logs", "host_metrics", "otlp_receiver", "self_monitoring"}) || !strings.Contains(r.err, `the site layer inserts the row "pillar-own"`) {
		t.Errorf("exit %d, the blocks are %v; stderr:\n%s", r.code, got, r.err)
	}
}

// The tier of agent render comes from the facts of the host, as its hook writes them.
func TestRenderReadsTheTierFromTheFactsOfTheHost(t *testing.T) {
	for facts, tier := range map[string]fleettemplates.Tier{
		"AIOPS_KERNEL=6.8.0-45-generic\nAIOPS_BTF=true\nAIOPS_DISTRO=ubuntu-24.04\nAIOPS_ARCH=amd64\nAIOPS_CGROUP=v2\n":              "A",
		"AIOPS_KERNEL=4.18.0-553.el8_10.x86_64\nAIOPS_BTF=true\nAIOPS_DISTRO=rocky-8.10\nAIOPS_ARCH=amd64\nAIOPS_CGROUP=v1\n":        "B",
		"AIOPS_KERNEL=3.10.0-1160.el7.x86_64\nAIOPS_BTF=false\nAIOPS_DISTRO=centos-7\nAIOPS_ARCH=amd64\nAIOPS_CGROUP=v1\n":           "C",
		"AIOPS_KERNEL=6.8.0-1015-raspi\nAIOPS_BTF=true\nAIOPS_DISTRO=ubuntu-24.04\nAIOPS_ARCH=arm64\nAIOPS_CGROUP=v2\n":              "A",
		"AIOPS_KERNEL=6.8.0-45-generic\nAIOPS_BTF=false\nAIOPS_DISTRO=unknown\nAIOPS_ARCH=riscv64\nAIOPS_CGROUP=v2\n":                "C",
		"AIOPS_KERNEL=6.8.0-45-generic\nAIOPS_BTF=true\nAIOPS_DISTRO=ubuntu-24.04\nAIOPS_ARCH=amd64\nAIOPS_CGROUP=v1\nFOREIGN=x=y\n": "C",
	} {
		r := ctl(t, "agent", "render", "--facts", write(t, "facts.env", facts, 0o600))
		if want := compose(t, registry(t), tier, "linux", nil); r.code != 0 || r.out != want {
			t.Errorf("%q: exit %d, stderr:\n%s\nthe blocks are %v, want those of tier %s, %v", facts, r.code, r.err, blocks(r.out), tier, blocks(want))
		}
	}
}

// A command line that names no host an agent runs on is a usage error, and a document that the
// templates of the profile do not take is refused with its file.
func TestRenderRefuses(t *testing.T) {
	other := write(t, "features.yaml", strings.Replace(architecture, "ebpfTraces", "runtimeSecurity", 1), 0o600)
	for _, c := range []struct {
		args []string
		code int
		err  string
	}{
		{[]string{"--tier", "A", "--arch", "AMD 64"}, 2, "AMD 64"},
		{[]string{"--tier", "E"}, 2, "the tiers are A, B and C"},
		{nil, 2, "--tier, or --facts of a host, is required"},
		{[]string{"--tier", "A", "-f", other}, 1, other},
		{[]string{"--tier", "A", "-f", "gone.yaml"}, 1, "/gone.yaml"},
	} {
		if r := ctl(t, append([]string{"agent", "render"}, c.args...)...); r.code != c.code || r.out != "" || !strings.Contains(r.err, c.err) {
			t.Errorf("%q: exit %d, stdout %q, stderr:\n%s", c.args, r.code, r.out, r.err)
		}
	}
}

// agent check asks the binary of the agent about every configuration of the document: what it
// refuses is refused with its words, and the rest is not.
func TestCheckTakesTheVerdictOfTheAgent(t *testing.T) {
	bin := write(t, "agent", `#!/bin/sh
if [ "$1" = --version ]; then echo "agent, version v1.21.3 (branch: HEAD)"; exit; fi
[ "$1" = validate ] && [ $# = 2 ] || exit 64
[ -z "$(env | grep -v '^_=\|^PWD=\|^OLDPWD=\|^SHLVL=')" ] || exit 65
if grep -q '^declare "fleet_ebpf_traces"' "$2"; then echo "no such thing" >&2; exit 1; fi
`, 0o700)
	r := ctl(t, "agent", "check", "--agent", bin)
	if r.code != 1 || strings.Count(r.out, "\n") != 2 || strings.Count(r.err, "no such thing") != 4 || !strings.Contains(r.err, "4 of 6") {
		t.Errorf("exit %d, stdout:\n%s\nstderr:\n%s", r.code, r.out, r.err)
	}
	if r := ctl(t, "agent", "check", "--agent", bin, "--tier", "C", "--os", "linux"); r.code != 0 || !regexp.MustCompile(`\Atier C, linux, amd64: accepted [0-9a-f]{64}\n\z`).MatchString(r.out) {
		t.Errorf("exit %d, stdout:\n%s\nstderr:\n%s", r.code, r.out, r.err)
	}
	other := write(t, "agent", "#!/bin/sh\necho 'agent, version v1.22.0'\n", 0o700)
	if r := ctl(t, "agent", "check", "--agent", other); r.code != 1 || r.out != "" || !strings.Contains(r.err, "1.21") || !strings.Contains(r.err, "v1.22.0") {
		t.Errorf("an agent of another version: exit %d, stdout:\n%s\nstderr:\n%s", r.code, r.out, r.err)
	}
}

// budget is the time of the job past which the trigger of assumption A7 of
// 04-c3-agent-fleet-gateway.md fires: an ADR then chooses between a smaller space and the gates
// at run time.
const budget = 10 * time.Minute

// space runs agent check with the agent bin on the whole input space of S7, the switches of the
// five feature keys, three tiers, two operating systems and the one pinned version, and returns
// how long it took. Each of the 192 points must compose and be accepted, and so must no document,
// which a fleet serves by default, and each form of the fields of host-logs. The agent must have
// read every output of a template that there is, which the golden files of the templates are.
func space(t *testing.T, bin string) time.Duration {
	shown := t.TempDir()
	bin = write(t, "agent", fmt.Sprintf("#!/bin/sh\n[ \"$1\" != validate ] || cp \"$2\" \"$(mktemp -p '%s')\" || exit 66\nexec '%s' \"$@\"\n", shown, bin), 0o700)
	keys := []string{"hostMetrics", "hostLogs", "otlpReceiver", "ebpfTraces", "ebpfProfiles"}
	line := regexp.MustCompile(`(?m)^tier ([ABC]), (linux|windows), amd64: accepted ([0-9a-f]{64})$`)
	var mu sync.Mutex
	points, start := map[string]bool{}, time.Now()
	const head = "apiVersion: aiops/v1\nkind: AgentFeatures\nmetadata: {name: point}\nfeatures:\n"
	t.Run("points", func(t *testing.T) {
		for on := range 1 << len(keys) {
			doc := head
			for i, k := range keys {
				doc += fmt.Sprintf("  %s: {enabled: %t%s}\n", k, on&(1<<i) != 0, map[string]string{"hostLogs": `, files: ["/var/log/app/*.log"]`, "ebpfProfiles": ", optIn: true"}[k])
			}
			t.Run(fmt.Sprintf("%05b", on), func(t *testing.T) {
				t.Parallel()
				r := ctl(t, "agent", "check", "-f", write(t, "features.yaml", doc, 0o600), "--agent", bin)
				if r.code != 0 {
					t.Errorf("exit %d:\n%s\n%s", r.code, doc, r.err)
				}
				mu.Lock()
				defer mu.Unlock()
				for _, m := range line.FindAllStringSubmatch(r.out, -1) {
					points[fmt.Sprintf("%05b %s %s", on, m[1], m[2])] = true
				}
			})
		}
		const files = `["/var/log/app/*.log", "/srv/\"a, b\"/[c]\n.log"]` // those of the golden files
		for name, fields := range map[string]string{"no document": "", "journal": "journal: true", "files": "journal: false, files: " + files, "journal and files": "files: " + files, "stamp alone": "journal: false"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				args := []string{"agent", "check", "--agent", bin}
				if fields != "" {
					args = append(args, "-f", write(t, "features.yaml", head+"  hostLogs: {"+fields+"}\n", 0o600))
				}
				if r := ctl(t, args...); r.code != 0 || len(line.FindAllString(r.out, -1)) != 6 {
					t.Errorf("exit %d:\n%s\n%s", r.code, r.out, r.err)
				}
			})
		}
	})
	took := time.Since(start)
	t.Logf("the whole input space: %d points in %s", len(points), took.Round(time.Millisecond))
	if len(points) != 192 {
		t.Errorf("%d points passed, want 192", len(points))
	}
	read := func(pattern string) map[string]string {
		names, err := filepath.Glob(pattern)
		if err != nil || len(names) == 0 {
			t.Fatalf("no file is %s (%v)", pattern, err)
		}
		out := map[string]string{}
		for _, name := range names {
			b, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			out[name] = string(b)
		}
		return out
	}
	configs := slices.Collect(maps.Values(read(filepath.Join(shown, "*"))))
	for name, body := range read("../../plugins/fleet-template-*/testdata/*.alloy") {
		block := " { }\n\n" + strings.TrimRight(body, "\n") + "\n}\n\nfleet_"
		if !slices.ContainsFunc(configs, func(c string) bool { return strings.Contains(c, block) }) {
			t.Errorf("the agent read no configuration with %s", name)
		}
	}
	return took
}

// Every point of the input space composes through agent check.
func TestWholeInputSpaceComposes(t *testing.T) {
	space(t, write(t, "agent", "#!/bin/sh\n[ \"$1\" = validate ] || echo 'agent, version v1.21.3'\n", 0o700))
}

// Every point of the input space passes the validate command of the pinned agent
// (04-c3-agent-fleet-gateway.md section 8). The target collector-validate gives it the agent;
// there the case may not skip.
func TestWholeInputSpaceValidates(t *testing.T) {
	bin := os.Getenv("AIOPS_AGENT_BIN")
	if bin == "" {
		t.Skip("AIOPS_AGENT_BIN is unset; make collector-validate sets it to the pinned agent")
	}
	// What the agent accepts says something only where it also refuses.
	for name, bad := range map[string]string{"an unknown block": "evil \"x\" { }\n", "a missing argument": "prometheus.scrape \"x\" { }\n", "no syntax": "a = {\n"} {
		if out, err := exec.CommandContext(t.Context(), bin, "validate", write(t, "bad", bad, 0o600)).CombinedOutput(); err == nil {
			t.Errorf("the agent accepts %s: %s", name, out)
		}
	}
	if took := space(t, bin); took > budget {
		t.Errorf("the validation took %s, more than %s: an ADR chooses between a smaller space and the gates at run time (04 assumption A7)", took, budget)
	}
}

// The version and the sum of the package that make collector-validate fetches are those that the
// register states for the agent, which are those that a host installs; and so for the oracle that
// make fleet-oracle fetches.
func TestThePinOfTheAgentIsThatOfTheRegister(t *testing.T) {
	read := func(p string) string {
		b, err := os.ReadFile(filepath.Join("..", "..", p))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	mk, reg := read("Makefile"), read("tools/upstream-components.yaml")
	of := func(name string) string {
		m := regexp.MustCompile(`(?m)^` + name + ` *:= *(\S+)$`).FindStringSubmatch(mk)
		return cmp.Or(strings.Join(m[min(1, len(m)):], ""), "nothing")
	}
	for name, file := range map[string]string{"AGENT": "alloy-%s-1.amd64.deb sha256:%s", "ORACLE": "shepherd_%s_linux_amd64.tar.gz sha256:%s"} {
		version := of(name + "_VERSION")
		if want := fmt.Sprintf(file, version, of(name+"_SHA256")); !strings.Contains(reg, want) || !strings.Contains(reg, "\n    pin: v"+version+"\n") {
			t.Errorf("the register does not hold %q at the pin v%s", want, version)
		}
	}
}
