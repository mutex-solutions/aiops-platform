// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/authoring"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The case of plugin verify on Podman in the machine of make systemd-units. Its file sorts
// before systemd_test.go, so that it runs before TestSystemdUnits, whose unit of
// example/echoer-remote, copied by root into the service manager, stays enabled there: a
// unit of the service manager of the unit name gives plugin verify the steps not-run
// (G3-D38), and plugin start of that id the systemd target.

// TestSystemdUnitsVerifyOnPodman runs plugin verify of the example on the rootless Podman
// of the site user, whose runner container gets --userns=keep-id (ADR-061 decision 80),
// and then the path of plugin smoke after its pack on the same artifact: install into the
// test-only profile of a throwaway home, enable, start with no kernel container, Boot of
// the released image on the network aiops-kernel-<hash> (ADR-047 decision 69; G3-D40),
// start again, which attaches it, and the row ACTIVE. The machine has no C toolchain, so
// the pack of smoke, whose step 4 runs the plugin's tests under -race, runs on the host,
// as the artifact of the case does (packedVar). The images of the case are built on the
// machine's Docker and pushed to a registry of the case.
func TestSystemdUnitsVerifyOnPodman(t *testing.T) {
	systemdUnits(t)
	must(t, "systemctl", "--user", "start", "podman.socket")
	t.Setenv("DOCKER_HOST", fmt.Sprintf("unix:///run/user/%d/podman/podman.sock", os.Getuid()))
	w := newVerifyWorld(t, "podman")
	const name = "verify and the path of smoke after its pack on the rootless Podman of the site user"
	t.Run(name, func(t *testing.T) {
		w := w.with(t)
		r := w.verify(w.spec)
		if r.code != 0 || len(steps(r.out)) != 4 || strings.Count(r.out, ": pass: ") != 4 {
			t.Errorf("plugin verify on Podman: exit %d, steps %q; want the four steps passed", r.code, steps(r.out))
		}
		w.left("plugin verify on Podman")
		home, err := os.MkdirTemp("", "v3-smoke-")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(home)
		x := w.with(t)
		x.env = append(os.Environ(), "AIOPS_HOME="+home, "AIOPS_KEY_PASSWORD=test")
		if err := writeFiles(home, map[string]string{"profiles/smoke/profile.yaml": "bundles: [aiops-core, aiops-selfhost, providers]\n",
			"bundles/providers/bundle.yaml": "- insert:\n    - {id: example-dispatch, plugin: aiops/example-dispatch, roles: [edge, api, worker]}\n"}); err != nil {
			t.Fatal(err)
		}
		x.ok(w.work, "trust", "add", "author.pub", "--ids", "example/*", "--runtimes", "remote")
		x.ok(w.work, "plugin", "install", w.spec, "--profile", "smoke")
		x.ok(w.work, "plugin", "enable", "echoer-remote:echoer-remote", "--profile", "smoke")
		defer func() { _ = x.try(w.work, "plugin", "remove", "example/echoer-remote", "--profile", "smoke") }()
		if r := x.ok(w.work, "plugin", "start", "example/echoer-remote"); !strings.Contains(r.errOut, "no kernel container of") {
			t.Errorf("the first start attached a kernel container: %q", r.errOut)
		}
		boot := func(action string) (launch.BootState, error) {
			return authoring.Tools{}.Boot(context.Background(), launch.BootRequest{Action: action, Image: w.server, Home: home, Profile: "smoke", Bound: time.Minute})
		}
		defer func() { _, _ = boot("stop") }()
		if _, err := boot("start"); err != nil {
			t.Fatalf("Boot start on Podman: %v", err)
		}
		if r := x.ok(w.work, "plugin", "start", "example/echoer-remote"); !strings.Contains(r.errOut, ": attached\n") {
			t.Errorf("the second start did not attach the kernel container: %q", r.errOut)
		}
		// As smoke does after the attach (S2b report section 4 (ao) 8).
		if _, err := boot("start"); err != nil {
			t.Fatalf("Boot start again on Podman: %v", err)
		}
		var st launch.BootState
		for end := time.Now().Add(2 * time.Minute); time.Now().Before(end); time.Sleep(time.Second) {
			if st, err = boot("state"); err == nil && rowIs(st, "echoer-remote:echoer-remote", kernel.Active) {
				break
			}
		}
		if !rowIs(st, "echoer-remote:echoer-remote", kernel.Active) {
			t.Errorf("the row is not ACTIVE within 2m: %+v, %v", st.Rows, err)
		}
	})
}

// TestSystemdUnitsRootfulPodmanSocket runs plugin start of the example on the socket of
// rootful Podman, which the job opens to the site user, while podman info of the site
// user reads its own rootless store: every fact of Podman is the socket's, so start
// refuses rootful Podman by name and starts nothing there (ADR-047 decisions 32 and 68;
// ADR-061 decision 45, its note of 2026-12-07).
func TestSystemdUnitsRootfulPodmanSocket(t *testing.T) {
	systemdUnits(t)
	w := newUnitWorld(t, true)
	t.Setenv("DOCKER_HOST", "unix:///run/podman/podman.sock")
	t.Cleanup(func() {
		_, _ = runtimeCmd(t, "docker", "rm", "-f", w.unit)
		_, _ = runtimeCmd(t, "docker", "network", "rm", w.unit)
		_, _ = runtimeCmd(t, "docker", "image", "rm", "-f", w.imageRef())
	})
	expectfail.Run(t, "plugin start reads rootless Podman from podman info and runs the unit on a rootful socket: round 4 of group 3 fixes it", func(tb testing.TB) {
		r := w.with(tb).try(w.env["PWD"], "plugin", "start", w.id)
		if r.code != 1 || !strings.Contains(r.errOut, "rootful Podman runs no unit of remote code") {
			tb.Errorf("plugin start on the rootful socket: exit %d, stderr %q; want rootful Podman refused by name", r.code, r.errOut)
		}
		if out, err := runtimeCmd(t, "docker", "ps", "-aq", "--filter", "name="+w.unit); err != nil || out != "" {
			tb.Errorf("the rootful socket holds the containers %q of the unit name (%v); want none", out, err)
		}
	})
}

// rowIs reports whether st holds the row id in state s.
func rowIs(st launch.BootState, id string, s kernel.State) bool {
	for _, r := range st.Rows {
		if r.ID == id {
			return r.State == s
		}
	}
	return false
}
