// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

// The only addresses under test belong to this exit. Use the clean
// machine's private engine for the probes, never the job's engine. No
// additional member joins a unit network (ADR-063 decision 27, G5-D15).
func checkIsolation(t *testing.T, clean *exitenv.Machine, home, helper, registry, forward string, server process, arts []artifact, instances map[string]process) {
	t.Helper()
	m := clean.With()
	m.T = t
	if len(arts) != 2 || len(instances) != 2 {
		t.Fatal("the isolation checks need both running units")
	}
	// Use the registry's address on this environment's network, not
	// the loopback address at which its forwarder serves the operator.
	field := fmt.Sprintf(`{{(index .NetworkSettings.Networks %q).IPAddress}}`, "aiops-exit-"+m.RunID()+"-clean")
	reg := exitenv.Docker(t, "container", "inspect", "-f", field, registry)
	host := exitenv.Docker(t, "container", "inspect", "-f", field, forward)
	if net.ParseIP(reg) == nil || net.ParseIP(host) == nil || reg == host {
		t.Fatal("expected the two addresses of the registry and its forwarder")
	}
	// A listener on the runtime host with no files to serve. The
	// control must answer before a negative counts.
	const port = ":7755"
	listener := strings.TrimSpace(m.Must("", "docker", "run", "-d", "--pull=never", "--network", "host", "--label", "aiops.exit.run="+m.RunID(),
		"--user", "65532:65532", "--cap-drop", "ALL", helper, "/exitnet", "serve", port, "/empty").Out)
	defer func() {
		got := m.Must("", "docker", "container", "inspect", "-f", `{{.Id}} {{index .Config.Labels "aiops.exit.run"}}`, listener).Out
		if len(listener) != 64 || strings.TrimSpace(got) != listener+" "+m.RunID() {
			t.Fatal("cannot confirm the identity of the fixture listener")
		}
		m.Must("", "docker", "logs", listener)
		m.Must("", "docker", "container", "rm", "-f", listener)
	}()
	outside := []string{reg + ":5000", host + port}
	control := m.DialFrom(helper, "host", outside...)
	for _, addr := range outside {
		if control[addr] != "connected" {
			t.Fatalf("no positive control for %s: %v", addr, control)
		}
	}
	units, ips := make([]string, 2), make([]string, 2)
	for i, a := range arts {
		units[i] = checkUnit(t, home, a)
		ip := strings.TrimSpace(m.Must("", "docker", "container", "inspect", "-f", `{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}`, instances[a.id].ID).Out)
		if net.ParseIP(ip) == nil || ip == ips[0] {
			t.Fatalf("%s: expected a distinct address on its unit network", a.id)
		}
		ips[i] = ip
	}
	for i, a := range arts {
		instance := instances[a.id]
		probe := func(p process, args ...string) string {
			cmd := []string{"docker", "run", "--rm", "--pull=never", "--network", "container:" + p.ID, "--label", "aiops.exit.run=" + m.RunID(),
				"--user", "65532:65532", "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true"}
			if p == instance {
				cmd = append(cmd, "--volumes-from", p.ID+":ro")
			}
			return strings.TrimSpace(m.Must("", append(append(cmd, helper, "/exitnet"), args...)...).Out)
		}
		for _, mode := range []string{"plain", "key"} {
			if got := probe(server, "hello", units[i]+":7443", mode); got != "connected\nrefused" {
				t.Errorf("%s: the %s client must reach the listener but get no answer: %q", a.id, mode, got)
			}
		}
		paths := []string{home, filepath.Join(home, "profiles/dev/plugins.lock"), filepath.Join(home, "run/reload.sock")}
		own := []string{"/aiops/identity/key.pem", "/aiops/identity/cert.pem", "/aiops/identity/kernel.pem"}
		opened := strings.Split(probe(instance, slices.Concat([]string{"open"}, own, paths)...), "\n")
		for _, file := range own {
			if !slices.Contains(opened, file+" opened") {
				t.Errorf("%s cannot open %s", a.id, file)
			}
		}
		for _, path := range paths {
			if !slices.ContainsFunc(opened, func(line string) bool {
				return strings.HasPrefix(line, path+" open "+path+": ") && (strings.HasSuffix(line, "no such file or directory") || strings.HasSuffix(line, "permission denied"))
			}) {
				t.Errorf("%s: the home and reload socket must be inaccessible: %q", a.id, opened)
			}
		}
		other := 1 - i
		resolved := strings.Split(probe(instance, "resolve", units[i], units[other], "registry", "outside.invalid"), "\n")
		want := []string{units[i] + " " + ips[i], units[other] + " none", "registry none", "outside.invalid none"}
		if !slices.Equal(resolved, want) {
			t.Errorf("%s: name lookup %v, want %v", a.id, resolved, want)
		}
		denied := append(slices.Clone(outside), ips[other]+":7443")
		denied = append(denied, bridgeControls(t, m, helper, units[i])...)
		local := ips[i] + ":7443"
		result := strings.Split(probe(instance, append([]string{"dial", local}, denied...)...), "\n")
		if !slices.Contains(result, local+" connected") {
			t.Fatalf("%s: the local listener did not answer", a.id)
		}
		for _, addr := range denied {
			if !slices.ContainsFunc(result, func(s string) bool {
				return strings.HasPrefix(s, addr+" dial tcp ") && strings.HasSuffix(s, "network is unreachable")
			}) {
				t.Errorf("%s: expected no route to %s, got %q", a.id, addr, result)
			}
		}
		instance.unchanged(t, m)
		checkMembers(t, m, units[i], instance, server)
	}
}

// An isolated bridge must have no IPv4 address. Docker does not report
// an IPv6 link-local address in IPAM. Where one exists, first require
// the fixture's listener to answer on the host side, then check the
// corresponding address from the sole interface of the instance.
func bridgeControls(t *testing.T, m *exitenv.Machine, helper, unit string) []string {
	t.Helper()
	id := strings.TrimSpace(m.Must("", "docker", "network", "inspect", "-f", "{{.Id}}", unit).Out)
	if len(id) != 64 {
		t.Fatalf("invalid network id for %s", unit)
	}
	bridge := "br-" + id[:12]
	list := strings.Fields(m.Must("", "docker", "run", "--rm", "--pull=never", "--network", "host", "--label", "aiops.exit.run="+m.RunID(),
		"--user", "65532:65532", "--cap-drop", "ALL", helper, "/exitnet", "addresses", bridge).Out)
	if len(list) == 0 || list[0] != bridge {
		t.Fatalf("the runtime did not report the bridge of %s", unit)
	}
	var targets []string
	for _, addr := range list[1:] {
		ip := net.ParseIP(addr)
		if ip == nil || ip.To4() != nil || !ip.IsLinkLocalUnicast() {
			t.Fatalf("unexpected host address on the bridge of %s", unit)
		}
		local := net.JoinHostPort(addr+"%"+bridge, "7755")
		// A newly assigned address may still be tentative.
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			result := m.DialFrom(helper, "host", local)[local]
			if result == "connected" {
				break
			}
			if time.Now().After(end) || !strings.Contains(result, "cannot assign requested address") {
				t.Fatalf("no control on the bridge of %s: %s", unit, result)
			}
		}
		targets = append(targets, net.JoinHostPort(addr+"%eth0", "7755"))
	}
	return targets
}
