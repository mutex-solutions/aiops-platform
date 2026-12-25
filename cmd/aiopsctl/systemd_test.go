// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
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

// enableUnit copies the unit file rel of the plugin of w, which install rendered, into
// the manager's directory under the unit name, as root through the sudoers rule of the
// job, and enables and starts it there: the first start, which is the operator's
// (ADR-061 decision 48; ADR-047 decisions 70 and 71).
func (w *unitWorld) enableUnit(rel string) {
	w.t.Helper()
	must(w.t, "sudo", "-n", "install", "-o", "root", "-g", "root", "-m", "0644", filepath.Join(w.home, "remote", "units", w.id, filepath.FromSlash(rel)),
		"/etc/systemd/system/"+w.unit+".service")
	must(w.t, "sudo", "-n", "systemctl", "daemon-reload")
	must(w.t, "sudo", "-n", "systemctl", "enable", "--now", w.unit+".service")
	for i := 0; i < 120 && !w.running(); i++ {
		time.Sleep(time.Second)
	}
	if !w.running() {
		w.t.Fatalf("the service manager runs no container %s: %s", w.unit, unitState(w.t, w.unit))
	}
}

// systemdCases are the cases of the systemd target, in order, on one site of each
// runtime, after root has copied and enabled the unit (ADR-063 decision 50; ADR-061
// decision 48; ADR-047 decisions 33, 37, 41, 44, 45, 56, 68 to 72).
var systemdCases = []struct {
	name string
	body func(w *unitWorld)
}{
	// The unit that the service manager runs is the rendered one: the pinned digest, the
	// user of the template, the one bind and the network of the unit name; plugin start
	// then runs no fragment, leaves the one container and attaches the kernel container
	// by a connect with no detach and no wait on both runtimes; enable reaches ACTIVE,
	// and under SELinux the directory of the instance carries
	// container_file_t, which its user reads.
	{"plugin start on the unit that root enabled", func(w *unitWorld) {
		_, digest, _ := strings.Cut(w.imageRef(), "@")
		got := docker(w.t, "inspect", "--format", "{{.Config.User}} {{len .Mounts}} {{range .Mounts}}{{.Source}} {{.Destination}} {{.RW}}{{end}}", w.unit)
		if want := fmt.Sprintf("65532:65532 1 %s /aiops/identity false", filepath.Join(w.home, "remote", "instances", "example", "echoer-remote")); got != want {
			w.t.Errorf("the container of the unit reads %q; want %q", got, want)
		}
		image := docker(w.t, "inspect", "--format", "{{.Image}}", w.unit)
		if w.podman {
			image = must(w.t, "podman", "inspect", "--format", "{{.ImageDigest}}", w.unit)
		}
		if image != digest {
			w.t.Errorf("the unit runs %s; want the pinned %s", image, digest)
		}
		id := docker(w.t, "inspect", "--format", "{{.Id}}", w.unit)
		out := w.start()
		if !strings.Contains(out, "running "+w.id) || !strings.Contains(out, "kernel container "+w.kernel+": attached") || strings.Contains(out, "waiting 5 s") {
			w.t.Errorf("plugin start: %q; want running, attached, and no wait", out)
		}
		if again := docker(w.t, "inspect", "--format", "{{.Id}}", w.unit); again != id {
			w.t.Errorf("plugin start replaced the container %s with %s", id, again)
		}
		if got, want := w.members(), strings.Join(slices.Sorted(slices.Values([]string{w.kernel, w.unit})), " "); got != want {
			w.t.Errorf("the members of %s: %q; want %q", w.unit, got, want)
		}
		w.ctl("plugin", "enable", w.row, "--profile", "u")
		w.active()
		// The internal listener, which aiopsctl has just reached, is on no network of an instance on Docker,
		// and on Podman it closes what an instance opens before a byte of it (ADR-047 decision 32, point 4).
		kernel := docker(w.t, "inspect", "--format", "{{with index .NetworkSettings.Networks \""+w.unit+"\"}}{{.IPAddress}}{{end}}", w.kernel)
		want := "connection refused"
		if w.podman {
			want = "EOF"
		}
		if out := w.probeIn("container:"+w.unit, "65532:65532", nil, "tls", net.JoinHostPort(kernel, w.admin), "-"); !strings.HasPrefix(out, "refused: ") || !strings.Contains(out, want) {
			w.t.Errorf("an instance that dials the internal listener at %s:%s: %q; want refused, %s", kernel, w.admin, out, want)
		}
		if label, err := runtimeCmd(w.t, "ls", "-dZ", filepath.Join(w.home, "remote", "instances", "example", "echoer-remote")); err != nil || !strings.Contains(label, ":container_file_t:s0 ") {
			w.t.Errorf("the label of the directory of the instance: %q, %v", label, err)
		}
	}},
	// plugin disable stops the unit through the service manager, under the policy rule
	// of the site user, and says that root's copy stays enabled; the service manager then
	// starts the instance again on its old key, which opens no stream, since the pin is
	// gone; plugin start makes a new credential and restarts the unit through the service
	// manager, and enable reaches ACTIVE on it (ADR-061 decisions 48 and 49; ADR-041
	// decision 26; ADR-047 decision 37).
	{"disable, the old key and a new credential", func(w *unitWorld) {
		r := w.ctl("plugin", "disable", w.row, "--profile", "u")
		if want := "the copy of " + w.unit + ".service that root installed stays enabled in the service manager"; !strings.Contains(r.errOut, want) {
			w.t.Errorf("disable: %q; want %q", r.errOut, want)
		}
		if state := unitState(w.t, w.unit); !strings.Contains(state, "ActiveState=inactive") && !strings.Contains(state, "ActiveState=failed") {
			w.t.Errorf("after disable the unit reads %q", state)
		}
		if enabled, _ := runtimeCmd(w.t, "systemctl", "is-enabled", w.unit+".service"); enabled != "enabled" {
			w.t.Errorf("after disable the unit is %q; want root's copy enabled", enabled)
		}
		w.gone("plugin disable")
		must(w.t, "systemctl", "start", w.unit+".service")
		for i := 0; i < 60 && !w.running(); i++ {
			time.Sleep(time.Second)
		}
		if r := w.try(w.env["PWD"], "plugin", "enable", w.row, "--profile", "u"); r.code != 1 || !strings.Contains(r.errOut, "holds no pin of "+w.id) {
			w.t.Errorf("enable while the service manager runs the old key: exit %d, %q; want the refusal of no pin", r.code, r.errOut)
		}
		if out := w.start(); !strings.Contains(out, "a new credential was made for "+w.id) || !strings.Contains(out, "restarted "+w.id) || !strings.Contains(out, "attached") {
			w.t.Errorf("plugin start after disable: %q", out)
		}
		w.ctl("plugin", "enable", w.row, "--profile", "u")
		w.active()
	}},
	// The user of the instance reads its three files and opens no other path of the home,
	// on rootful Docker and on rootless Podman (ADR-041 decision 37).
	{"the files that the user of the instance opens", func(w *unitWorld) {
		unitCases[3].body(w)
	}},
	// What plugin start refuses on the network of the unit name that exists before the
	// unit runs: on Docker a network that is not internal and one in which the host holds
	// an address; on Podman each point of ADR-047 decision 68 (ADR-047 decisions 41 and
	// 50).
	{"what plugin start refuses", func(w *unitWorld) {
		w.ctl("plugin", "disable", w.row, "--profile", "u")
		of := "a network named " + w.unit + " exists and is not the network of the unit of " + w.id + " of " + w.home + ": "
		cases := map[string][]string{"it is not internal": nil, "the host holds the address": {"--internal"}}
		if w.podman {
			cases = map[string][]string{"it is not internal": nil, "it has IPv6": {"--internal", "--ipv6"}, "it has no resolver": {"--internal", "--disable-dns"},
				"it has the options isolate=false": {"--internal", "-o", "isolate=false"}}
		}
		prog := "docker"
		if w.podman {
			prog = "podman"
		}
		for want, args := range cases {
			must(w.t, prog, append(append([]string{"network", "create"}, args...), w.unit)...)
			if r := w.try(w.env["PWD"], "plugin", "start", w.id); r.code != 1 || !strings.Contains(r.errOut, of+want) {
				w.t.Errorf("plugin start on a network of %q: exit %d, stderr %q; want %q", args, r.code, r.errOut, of+want)
			}
			if w.running() {
				w.t.Errorf("plugin start on a network of %q started the instance", args)
			}
			must(w.t, prog, "network", "rm", w.unit)
		}
		w.start()
		w.ctl("plugin", "enable", w.row, "--profile", "u")
		w.active()
	}},
	// plugin remove stops the unit through the service manager before its files go.
	{"remove", func(w *unitWorld) {
		r := w.ctl("plugin", "remove", w.id, "--profile", "u")
		if want := "the copy of " + w.unit + ".service that root installed stays enabled in the service manager"; !strings.Contains(r.errOut, want) {
			w.t.Errorf("remove: %q; want %q", r.errOut, want)
		}
		w.gone("plugin remove")
	}},
}

// TestSystemdUnitsReplaceAStoppedContainerOfTheFragment runs plugin start of the example
// on the compose target, stops its container, as a reboot leaves it, and has root copy
// and enable the unit, whose start fails on the name of that container: plugin start
// then removes the container, which the fragment of this home made, and starts the unit
// through the service manager, which runs the instance (ADR-047 decisions 33 and 52;
// ADR-061 decision 48). It runs before TestSystemdUnits, while the service manager
// holds no unit of the example.
func TestSystemdUnitsReplaceAStoppedContainerOfTheFragment(t *testing.T) {
	systemdUnits(t)
	w := newUnitWorld(t, false)
	t.Cleanup(func() { _, _ = runtimeCmd(t, "systemctl", "stop", w.unit+".service") })
	if out := w.start(); !strings.Contains(out, "started "+w.id) {
		t.Fatalf("plugin start on the compose target: %q", out)
	}
	docker(t, "stop", w.unit)
	must(t, "sudo", "-n", "install", "-o", "root", "-g", "root", "-m", "0644", filepath.Join(w.home, "remote", "units", w.id, w.unit+".service"),
		"/etc/systemd/system/"+w.unit+".service")
	must(t, "sudo", "-n", "systemctl", "daemon-reload")
	_, _ = runtimeCmd(t, "sudo", "-n", "systemctl", "enable", "--now", w.unit+".service")
	r := w.try(w.env["PWD"], "plugin", "start", w.id)
	if state := unitState(t, w.unit); r.code != 0 || !w.running() || !strings.Contains(state, "ActiveState=active") {
		t.Errorf("plugin start on the systemd target beside a stopped container of the fragment: exit %d, stderr %q, the unit %s; want it started by the service manager", r.code, r.errOut, state)
	}
}

// TestSystemdUnits runs the cases of the systemd target in the machine, as the site
// user: the unit for Docker on the pinned Docker as a service of the machine, then the
// unit for Podman on the rootless Podman of the site user, whose socket the cases start
// (ADR-063 decision 50; ADR-061 decision 48; ADR-047 decisions 70 and 71).
//
// It runs after TestSystemdUnitsReplaceAStoppedContainerOfTheFragment, the case before
// it in this file, which leaves root's copy of the unit of the example enabled and
// stopped; enableUnit installs its own copy over it.
func TestSystemdUnits(t *testing.T) {
	systemdUnits(t)
	for _, rt := range []string{"docker", "podman"} {
		t.Run(rt, func(t *testing.T) {
			if rt == "podman" {
				must(t, "systemctl", "--user", "start", "podman.socket")
			}
			w := newUnitWorld(t, rt == "podman")
			file := w.unit + ".service"
			if rt == "podman" {
				file = "podman/" + file
			}
			w.enableUnit(file)
			for _, c := range systemdCases {
				t.Run(c.name, func(t *testing.T) { c.body(w.with(t)) })
			}
		})
	}
}
