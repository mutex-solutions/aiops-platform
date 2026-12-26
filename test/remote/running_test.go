// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"crypto/sha256"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"hash/crc32"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/examples/caller"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

// C3: start and enable are separate operator actions. An existing healthy
// unit must be reused, without replacing the instance or the kernel.
func startInstances(t *testing.T, clean *exitenv.Machine, home string, server process, arts []artifact) map[string]process {
	m := clean.With()
	m.T = t
	before := waitState(t, home, func(s teststate.State) bool { return s.Ready })
	instances := make(map[string]process)
	for _, a := range arts {
		unit := checkUnit(t, home, a)
		r := m.Must("", "aiopsctl", "plugin", "start", a.id)
		if !strings.Contains(r.ErrOut, "started "+a.id+": "+a.image+"\n") || !strings.Contains(r.ErrOut, "kernel container exit-kernel: attached\n") ||
			strings.Contains(r.ErrOut, "waiting 5 s after the first attach") {
			t.Fatalf("start %s: %s", a.id, r.ErrOut)
		}
		instance := inspectProcess(t, m, unit)
		if instance.Image != a.image {
			t.Fatalf("%s: running %s instead of %s", a.id, instance.Image, a.image)
		}
		instances[a.id] = instance
		checkProcess(t, m, home, a, unit, instance)
		checkMembers(t, m, unit, instance, server)
		server.unchanged(t, m)
		r = m.Must("", "aiopsctl", "plugin", "enable", a.row(), "--profile", "dev")
		var generation uint64
		var digest string
		_, result, ok := strings.Cut(r.ErrOut, "result passed, generation ")
		if _, err := fmt.Sscanf(result, "%d, digest %s", &generation, &digest); !ok || err != nil || r.Out != "" {
			t.Fatalf("enable %s: %s%s", a.row(), r.Out, r.ErrOut)
		}
		s := waitState(t, home, func(s teststate.State) bool {
			return s.Reload != nil && s.Reload.Generation >= generation && active(s, a.row())
		})
		if s.Reload.Status != "passed" || s.Reload.Generation != generation || s.Reload.Digest != digest || s.Generation <= before.Generation {
			t.Fatalf("enable %s: unexpected committed state: %+v", a.row(), s)
		}
		before = s
	}
	_, disabled := exitenv.Dev(t)
	for _, row := range before.Rows {
		if (row.State == "ACTIVE") == slices.Contains(disabled, row.ID) {
			t.Errorf("%s: state %q, and %v alone are disabled", row.ID, row.State, disabled)
		}
	}
	for _, a := range arts {
		r := m.Must("", "aiopsctl", "plugin", "start", a.id)
		if !strings.Contains(r.ErrOut, "running "+a.id+": "+a.image+"\n") || !strings.Contains(r.ErrOut, "kernel container exit-kernel: already attached\n") {
			t.Errorf("second start of %s: %s", a.id, r.ErrOut)
		}
		instance := instances[a.id]
		instance.unchanged(t, m)
		server.unchanged(t, m)
		checkMembers(t, m, checkUnit(t, home, a), instance, server)
		checkIdentities(t, m, home, a, instance, server)
	}
	return instances
}

func checkMembers(t *testing.T, m *exitenv.Machine, unit string, instance, server process) {
	t.Helper()
	var n struct {
		Internal, EnableIPv6 bool
		Driver               string
		Options              map[string]string
		IPAM                 struct {
			Config []struct{ Subnet, Gateway string }
		}
		Containers map[string]struct{ Name string }
	}
	r := m.Must("", "docker", "network", "inspect", "-f", "{{json .}}", unit)
	if err := json.Unmarshal([]byte(r.Out), &n); err != nil || !n.Internal || n.EnableIPv6 || n.Driver != "bridge" ||
		len(n.IPAM.Config) != 1 || n.IPAM.Config[0].Subnet == "" || n.IPAM.Config[0].Gateway != "" ||
		n.Options["com.docker.network.bridge.gateway_mode_ipv4"] != "isolated" || n.Options["com.docker.network.bridge.gateway_mode_ipv6"] != "isolated" || len(n.Containers) != 2 ||
		n.Containers[instance.ID].Name != unit || n.Containers[server.ID].Name != "exit-kernel" {
		t.Fatalf("%s must hold only the instance and the kernel: %+v, %v", unit, n, err)
	}
}

// ADR-041 decision 21 names the public certificate by the SHA-256 of its
// DER encoding. A message about a refusal is not a verified identity.
func checkIdentities(t *testing.T, m *exitenv.Machine, home string, a artifact, instance, server process) {
	t.Helper()
	check := func(p process, cert, message, name string) {
		block, _ := pem.Decode([]byte(exitenv.Read(t, cert)))
		if block == nil || block.Type != "CERTIFICATE" {
			t.Fatalf("no certificate at %s", cert)
		}
		fingerprint := fmt.Sprintf("%x", sha256.Sum256(block.Bytes))
		r := m.Must("", "docker", "logs", p.ID)
		for line := range strings.Lines(r.Out + r.ErrOut) {
			if strings.Contains(line, message) && strings.Contains(line, name) && strings.Contains(line, fingerprint) {
				return
			}
		}
		t.Errorf("%s: no verified identity for %s with fingerprint %s", p.ID, name, fingerprint)
	}
	check(server, filepath.Join(home, "remote", "pins", a.id, "cert.pem"), "the identity of a plugin", a.id)
	check(instance, filepath.Join(home, "remote", "kernel", "cert.pem"), "the kernel", "aiops-kernel")
}

// C4: the caller acknowledges this particular request by its digest. The
// expected replies follow the two fixture implementations, including the
// CRC-32 of the UTF-8 bytes in the Python case.
func checkReplies(t *testing.T, home string) {
	run := filepath.Join(home, "run")
	const msg = "hello from the exit"
	tmp := filepath.Join(run, ".call.json")
	exitenv.Write(t, tmp, msg)
	if err := os.Rename(tmp, filepath.Join(run, caller.Control)); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("%x", sha256.Sum256([]byte(msg)))
	echo := map[string]caller.Reply{"echo": {Reply: "echo: " + msg}}
	stamp := map[string]caller.Reply{"stamper-remote": {Reply: fmt.Sprintf("stamper-remote:%08x", crc32.ChecksumIEEE([]byte(msg)))}}
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(25 * time.Millisecond) {
		var got caller.Outcome
		b, err := os.ReadFile(filepath.Join(run, caller.Result))
		if err == nil && json.Unmarshal(b, &got) == nil && got.Request == want {
			if !maps.Equal(got.Echoers, echo) || !maps.Equal(got.Stampers, stamp) {
				t.Errorf("caller: %+v; want %v and %v", got, echo, stamp)
			}
			return
		}
	}
	t.Fatalf("no result for the caller request %s", want)
}

// C5: the rows are those of the shipped dev, of the profile layer and of the two artifacts, groups included.
// Each installed artifact mounts under a group row, and neither artifact's bundle inserts another group. Check
// the two installed manifests as well as the embedded ones for process scope alone.
func checkComposition(t *testing.T, x *exitenv.Exit, home string) {
	d, err := boot.ReadDistribution("distribution.yaml", x.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	fsys := os.DirFS(home)
	lock, err := boot.ReadLock(fsys, "dev")
	if err != nil {
		t.Fatal(err)
	}
	installed := map[string][]byte{}
	for _, e := range lock {
		k, err := boot.ReadKept(fsys, e.ID, e.Digest)
		if err != nil {
			t.Fatal(err)
		}
		installed[e.ID] = k.Manifest
	}
	s := waitState(t, home, func(s teststate.State) bool { return s.Ready })
	want, disabled := exitenv.Dev(t, "core:group", "core:group", "acme/echo", "acme/stamper-remote", "aiops-test/test-state", "aiops/example-caller", "aiops/example-dispatch")
	var plugins []string
	for _, r := range s.Rows {
		plugins = append(plugins, r.Plugin)
		if r.Plugin == "core:group" { // no manifest to check for process scope
			continue
		}
		data := installed[r.Plugin]
		if data == nil {
			data = d.Plugins[r.Plugin].Manifest
		}
		man, err := boot.ReadManifest(r.Plugin, data, boot.ManifestLenient)
		if err != nil || !slices.Equal(man.Scope, []string{"process"}) || (r.State == "ACTIVE") == slices.Contains(disabled, r.ID) {
			t.Errorf("%s: expected ACTIVE, but for the disabled %v, and process scope, got %s, %v, %v", r.ID, disabled, r.State, man.Scope, err)
		}
	}
	slices.Sort(plugins)
	if !slices.Equal(plugins, want) {
		t.Errorf("composition: %v, want %v", plugins, want)
	}
}
