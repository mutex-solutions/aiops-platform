// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
)

// The cases of the CI job systemd-units (ADR-063 decision 50; G3-D9 and G3-D30): rows
// of ADR-047 decision 39 and of its runs on Podman that the code of the systemd target
// rests on, run again inside the pinned Fedora machine, whose init is systemd, on the
// pinned Docker as a service of the machine and on the rootless Podman of the site
// user. They run as the site user, with AIOPS_REMOTE_RUNTIME=systemd, which make
// systemd-units sets in the machine; -short and every other run skip them, and the
// target fails on a skip. Root's steps go through the sudoers rule of the job, and the
// start, stop and restart of remote-plugin-*.service through its polkit rule, both an
// operator's setup (ADR-061 decision 48, its note of 2026-12-07).

// systemdUnits skips t unless make systemd-units runs it.
func systemdUnits(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("needs the machine of make systemd-units")
	}
	if os.Getenv("AIOPS_REMOTE_RUNTIME") != "systemd" {
		t.Skip("AIOPS_REMOTE_RUNTIME is not systemd; make systemd-units sets it inside its machine")
	}
}

// must runs a program and fails t when it fails.
func must(t testing.TB, name string, args ...string) string {
	t.Helper()
	out, err := runtimeCmd(t, name, args...)
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return out
}

// installUnit installs text as the unit file of unit, as root through the sudoers rule
// of the job, and reloads the service manager.
func installUnit(t *testing.T, unit, text string) {
	t.Helper()
	f := filepath.Join(t.TempDir(), unit+".service")
	if err := os.WriteFile(f, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	must(t, "sudo", "-n", "install", "-o", "root", "-g", "root", "-m", "0644", f, "/etc/systemd/system/"+unit+".service")
	must(t, "sudo", "-n", "systemctl", "daemon-reload")
}

// unitState returns the active state, the result and the count of restarts of unit.
func unitState(t testing.TB, unit string) string {
	t.Helper()
	return strings.ReplaceAll(must(t, "systemctl", "show", unit+".service", "-p", "ActiveState", "-p", "Result", "-p", "NRestarts"), "\n", " ")
}

// stoppedStays stops the container of unit through runtime, then checks that the unit
// has ended and that the service manager has not started it again 10 s later: no
// restart, no container (row 9 of ADR-047 decision 39; row P4-UNIT).
func stoppedStays(t *testing.T, runtime, unit string) {
	t.Helper()
	must(t, runtime, "stop", "-t", "5", unit)
	deadline := time.Now().Add(30 * time.Second)
	for strings.Contains(unitState(t, unit), "ActiveState=active") && time.Now().Before(deadline) {
		time.Sleep(time.Second)
	}
	time.Sleep(10 * time.Second)
	state := unitState(t, unit)
	if strings.Contains(state, "ActiveState=active") || strings.Contains(state, "ActiveState=activating") || !strings.Contains(state, "NRestarts=0") {
		t.Errorf("after a stop through %s the unit %s reads %q; want it ended and not started again", runtime, unit, state)
	}
	if out := must(t, runtime, "ps", "-a", "--filter", "name=^"+unit+"$", "--format", "{{.Names}}"); out != "" {
		t.Errorf("after a stop through %s the containers of %s: %q; want none", runtime, unit, out)
	}
}

// standInImage builds the stand-in image on the machine's Docker, pushes it to a
// registry of the case and returns its reference by digest and its digest.
func standInImage(t *testing.T, label string) (string, string) {
	t.Helper()
	dir, d := buildStandIn(t, label)
	return push(t, ocitest.New(t, ocitest.Options{}), "guard/stand-in", dir, d), d
}

// The first process of the machine is systemd (ADR-063 decision 50, "a runner whose init
// is systemd"); the job logs its version (ADR-054 decision 53).
func TestSystemdUnitsHostInit(t *testing.T) {
	systemdUnits(t)
	comm, err := os.ReadFile("/proc/1/comm")
	if err != nil || strings.TrimSpace(string(comm)) != "systemd" {
		t.Fatalf("the first process is %q (%v); want systemd", comm, err)
	}
	t.Log(strings.SplitN(must(t, "systemctl", "--version"), "\n", 2)[0])
}

// Row 9 of ADR-047 decision 39, on the pinned Docker as a service of the machine: the
// unit of the recorded form, copied by root and enabled, creates the network and runs
// the container; a container stopped through the runtime is not started again.
func TestSystemdUnitsDockerUnit(t *testing.T) {
	systemdUnits(t)
	ref, d := standInImage(t, "9")
	unit, instance := unitName(t), t.TempDir()
	t.Cleanup(func() { _, _ = runtimeCmd(t, "docker", "network", "rm", unit) })
	installUnit(t, unit, `[Unit]
Description=A unit of the case of row 9
[Service]
ExecStartPre=-docker network create --internal --ipv6=false -o com.docker.network.bridge.gateway_mode_ipv4=isolated -o com.docker.network.bridge.gateway_mode_ipv6=isolated `+unit+`
ExecStart=docker run --rm --name `+unit+` --network `+unit+` --user 65532:65532 --cap-drop ALL --security-opt no-new-privileges --mount type=bind,src=`+instance+`,dst=/aiops/identity,readonly `+ref+`
ExecStop=docker stop `+unit+`
[Install]
WantedBy=multi-user.target
`)
	must(t, "sudo", "-n", "systemctl", "enable", "--now", unit+".service")
	for i := 0; i < 30 && must(t, "docker", "ps", "--filter", "name=^"+unit+"$", "--format", "{{.Names}}") == ""; i++ {
		time.Sleep(time.Second)
	}
	if got, want := must(t, "docker", "inspect", "--format", "{{.State.Running}} {{.Image}} {{.Config.User}} {{.HostConfig.CapDrop}}", unit), "true "+d+" 65532:65532 [ALL]"; got != want {
		t.Errorf("the container of the unit reads %q; want %q", got, want)
	}
	want := "true false map[com.docker.network.bridge.gateway_mode_ipv4:isolated com.docker.network.bridge.gateway_mode_ipv6:isolated]"
	if got := must(t, "docker", "network", "inspect", "--format", "{{.Internal}} {{.EnableIPv6}} {{.Options}}", unit); got != want {
		t.Errorf("the network that the unit made: %q; want %q", got, want)
	}
	stoppedStays(t, "docker", unit)
}

// podmanUnit is the unit for the rootless Podman of the site user in the form of row
// P4-UNIT of ADR-047: root copies it, it runs as the site user, and it starts the
// instance only on a network of the unit name that passes the check of ADR-047
// decision 68.
func podmanUnit(unit, ref, instance string) string {
	uid, gid := strconv.Itoa(os.Getuid()), strconv.Itoa(os.Getgid())
	return `[Unit]
Description=A unit of the case of row P4-UNIT
Requires=user@` + uid + `.service
After=user@` + uid + `.service
[Service]
User=` + uid + `
Group=` + gid + `
Environment=XDG_RUNTIME_DIR=/run/user/` + uid + `
ExecStartPre=-podman network create --internal ` + unit + `
ExecStartPre=sh -c 'r="$$(podman info --format {{.Host.Security.Rootless}}/{{.Host.NetworkBackend}}) $$(podman network inspect --format "{{.Driver}}/{{.Internal}}/{{.IPv6Enabled}}/{{.DNSEnabled}}/{{len .Subnets}}/{{.Options}}" ` + unit + `)"; [ "$$r" = "true/netavark bridge/true/false/true/1/map[]" ] || { echo "network ` + unit + ` is not the network of the unit: $$r"; exit 1; }'
ExecStart=podman run --rm --name ` + unit + ` --network ` + unit + ` --user 65532:65532 --cap-drop ALL --security-opt no-new-privileges --mount type=bind,src=` + instance + `,dst=/aiops/identity,readonly ` + ref + `
ExecStop=podman stop ` + unit + `
[Install]
WantedBy=multi-user.target
`
}

// Row P4-UNIT on the rootless Podman of the site user: the unit, copied by root and
// enabled, runs the site user's Podman, on a network that it made and that passes the
// check; the policy rule lets the site user restart it and no other unit; a container
// stopped through the runtime is not started again.
func TestSystemdUnitsPodmanUnit(t *testing.T) {
	systemdUnits(t)
	ref, _ := standInImage(t, "p4")
	must(t, "podman", "pull", ref)
	t.Cleanup(func() { _, _ = runtimeCmd(t, "podman", "image", "rm", "-f", ref) })
	unit, instance := unitName(t), t.TempDir()
	t.Cleanup(func() { _, _ = runtimeCmd(t, "podman", "network", "rm", "-f", unit) })
	installUnit(t, unit, podmanUnit(unit, ref, instance))
	must(t, "sudo", "-n", "systemctl", "enable", "--now", unit+".service")
	running := func() string {
		t.Helper()
		for i := 0; i < 30; i++ {
			if out, err := runtimeCmd(t, "podman", "inspect", "--format", "{{.Id}} {{.State.Running}} {{.Config.User}}", unit); err == nil && strings.HasSuffix(out, " true 65532:65532") {
				return out
			}
			time.Sleep(time.Second)
		}
		t.Fatalf("the unit %s runs no container of the site user's Podman: %s", unit, unitState(t, unit))
		return ""
	}
	first := running()
	if got, want := must(t, "podman", "network", "inspect", "--format", "{{.Driver}}/{{.Internal}}/{{.IPv6Enabled}}/{{.DNSEnabled}}/{{len .Subnets}}/{{.Options}}", unit), "bridge/true/false/true/1/map[]"; got != want {
		t.Errorf("the network of the unit: %q; want %q", got, want)
	}
	must(t, "systemctl", "restart", unit+".service")
	if again := running(); again == first {
		t.Errorf("systemctl restart left the container %s; want a new one", first)
	}
	if out, err := runtimeCmd(t, "systemctl", "restart", "systemd-journald.service"); err == nil {
		t.Errorf("the site user restarted systemd-journald.service: %s; the policy rule is for remote-plugin-*.service alone", out)
	}
	stoppedStays(t, "podman", unit)
}

// Row P4-BAD-NET: the unit fails to start, and creates no container, on each network of
// its name that is not the network of the rendering.
func TestSystemdUnitsPodmanBadNetwork(t *testing.T) {
	systemdUnits(t)
	ref, _ := standInImage(t, "p4-bad")
	must(t, "podman", "pull", ref)
	t.Cleanup(func() { _, _ = runtimeCmd(t, "podman", "image", "rm", "-f", ref) })
	unit, instance := unitName(t), t.TempDir()
	installUnit(t, unit, podmanUnit(unit, ref, instance))
	for _, bad := range [][]string{{}, {"--internal", "--ipv6"}, {"--internal", "--disable-dns"}, {"--internal", "-o", "isolate=false"}} {
		must(t, "podman", append(append([]string{"network", "create"}, bad...), unit)...)
		if out, err := runtimeCmd(t, "systemctl", "start", unit+".service"); err == nil {
			t.Errorf("the unit started on the network of %q: %s", bad, out)
		}
		if state := unitState(t, unit); !strings.Contains(state, "ActiveState=failed") || !strings.Contains(state, "Result=exit-code") {
			t.Errorf("on the network of %q the unit reads %q; want failed with exit-code", bad, state)
		}
		if out := must(t, "podman", "ps", "-a", "--filter", "name=^"+unit+"$", "--format", "{{.Names}}"); out != "" {
			t.Errorf("on the network of %q the unit created %q; want no container", bad, out)
		}
		must(t, "podman", "network", "rm", "-f", unit)
	}
}
