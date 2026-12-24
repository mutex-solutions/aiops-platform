// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	stampers "github.com/mutex-solutions/aiops-platform/sdk/def/stampers/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

// Only the SDK built for this release lacks a hash in the template. Each
// venv installs the nine dependency pins under their hashes first.
func pip(m *exitenv.Machine, dir, action string, args ...string) {
	m.T.Helper()
	cmd := []string{"pip", action, "--no-index", "--find-links", "http://packages", "--trusted-host", "packages", "--only-binary=:all:", "--no-deps"}
	m.Must(dir, append(cmd, args...)...)
}

func installPins(m *exitenv.Machine, dir string) {
	pip(m, dir, "install", "--require-hashes", "-r", "constraints.txt", "-r", "constraints-test.txt")
	pip(m, dir, "install", "-r", "requirements-test.txt")
	m.Must(dir, "pip", "check")
}

// P1 proves that the work list names just the obligations the stubs fail,
// not a failure to install, load or start the skeleton.
func pythonSkeleton(t *testing.T, py *exitenv.Machine) string {
	m := py.With()
	m.T = t
	dir := filepath.Join(m.Work, "stamper-remote")
	m.Must("", "aiopsctl", "plugin", "new", "stampers", "acme/stamper-remote", "--lang", "python")
	installPins(m, dir)
	m.Must(dir, "aiops-sdk", "manifest", "./")
	file := filepath.Join(dir, "plugin.yaml")
	man, err := boot.ReadManifest(file, []byte(exitenv.Read(t, file)), boot.ManifestStrict)
	if err != nil || man.ID != "acme/stamper-remote" || !slices.Equal(man.Runtimes, []string{"remote"}) {
		t.Fatalf("aiops-sdk manifest: %s %v, %v", man.ID, man.Runtimes, err)
	}
	checkReport(t, m, dir, "p1", 1, operations.StepSkipped)
	return dir
}

// All seven cases run on the proxy. It meets cancel and release even for
// the skeleton. The remote runner reports failures in id order, not in
// the order in which the suite ran them (ADR-061 decision 51).
func checkStamperFailures(t *testing.T, got []launch.Diagnostic, stderr string) {
	t.Helper()
	failed := []string{"stampers/disabled-for-tenant", "stampers/register", "stampers/stable", "stampers/stamp", "stampers/two-tenants"}
	all := append(slices.Clone(failed), "stampers/cancel", "stampers/release")
	slices.Sort(all)
	if !slices.Equal(slices.Sorted(slices.Values(stampers.Obligations)), all) {
		t.Fatalf("unexpected stampers suite: %v, want all seven obligations", stampers.Obligations)
	}
	var want []launch.Diagnostic
	var lines []string
	for _, id := range failed {
		text := id + ": the obligation failed"
		want = append(want, launch.Diagnostic{Check: id, Text: text})
		lines = append(lines, "  "+text)
	}
	if !slices.Equal(got, want) {
		t.Errorf("step 5: got %+v, want one failure each for %v", got, failed)
	}
	_, rest, start := strings.Cut(stderr, "step 5 conformance: fail\n")
	block, _, end := strings.Cut(rest, "step 6 effects: skipped\n")
	if !start || !end || block != strings.Join(lines, "\n")+"\n" || strings.Count(stderr, ": the obligation failed") != len(failed) {
		t.Errorf("step 5: unexpected work list on stderr: %q", stderr)
	}
}

// P2 changes just the stub in the one shared directory. The generated
// test uses aiops_sdk.testing.host() with the release's own aiopsctl.
func fillStamper(t *testing.T, x *exitenv.Exit, py, author *exitenv.Machine, dir string) {
	p, a := py.With("AIOPSCTL=/bin/aiopsctl"), author.With()
	p.T, a.T = t, t
	file := filepath.Join("acme_stamper_remote", "__main__.py")
	fixture := filepath.Join(x.Repo, "test", "remote", "testdata", "stamper", file)
	exitenv.Write(t, filepath.Join(dir, file), exitenv.Read(t, fixture))
	r := p.Run(dir, "pytest", "-rA", "tests")
	if r.Code != 0 {
		t.Fatalf("pytest tests: exit %d\n%s%s", r.Code, r.Out, r.ErrOut)
	}
	if err := exitenv.CheckPytestPassed(r.Out+r.ErrOut, "tests/test_acme_stamper_remote.py::test_conformance"); err != nil {
		t.Fatalf("the generated pytest case did not pass: %v", err)
	}
	rep := checkReport(t, p, dir, "p2", 0, operations.StepNotRun)
	if !slices.ContainsFunc(rep.Steps[6].Diagnostics, func(d launch.Diagnostic) bool {
		return d.Check == "7" && strings.Contains(d.Text, launch.ErrNoRuntime.Error())
	}) {
		t.Errorf("step 7 did not name the missing container runtime: %+v", rep.Steps[6])
	}
	installPins(a, dir)
	pip(a, dir, "download", "-d", "wheels", "--require-hashes", "-r", "constraints.txt")
	pip(a, dir, "download", "-d", "wheels", "-r", "requirements.txt", "-r", "requirements-test.txt")
	checkReport(t, a, dir, "p2-author", 0, operations.StepPass)
}

// Distribution logs requests on the container's output streams. Count
// only successful GETs during the action, not the initial seed or our checks.
func registryLog(t *testing.T, id string) string {
	t.Helper()
	b, err := exec.CommandContext(t.Context(), "docker", "logs", id).CombinedOutput()
	if err != nil {
		t.Fatalf("read the job registry log: %v", err)
	}
	return string(b)
}

func checkRegistryReads(t *testing.T, registry, before string, paths []string) {
	t.Helper()
	after := registryLog(t, registry)
	for _, path := range paths {
		count := func(log string) int {
			n := 0
			for line := range strings.Lines(log) {
				if strings.Contains(line, "GET "+path) && strings.Contains(line, `HTTP/1.1" 200 `) {
					n++
				}
			}
			return n
		}
		if count(after) <= count(before) {
			t.Errorf("no new successful GET of %s in the registry log", path)
		}
	}
}
