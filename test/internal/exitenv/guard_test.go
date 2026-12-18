// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The remote Go template requires all five SDK modules directly before
// tidy. A module missing any one of them, or holding a replace, is refused.
func TestExitHelperRemoteGoMod(t *testing.T) {
	const version = "v0.0.0-rc.1"
	const good = `module acme/echo

go 1.26.0

require (
	github.com/mutex-solutions/aiops-platform/sdk ` + version + `
	github.com/mutex-solutions/aiops-platform/sdk/kernel ` + version + `
	github.com/mutex-solutions/aiops-platform/sdk/remote ` + version + `
	github.com/mutex-solutions/aiops-platform/sdk/remotehost ` + version + `
	github.com/mutex-solutions/aiops-platform/sdk/testkit ` + version + `
)
`
	if err := CheckRemoteGoMod(good, version); err != nil {
		t.Fatalf("the template module is refused: %v", err)
	}
	for _, sub := range []string{"", "/kernel", "/remote", "/remotehost", "/testkit"} {
		line := "\tgithub.com/mutex-solutions/aiops-platform/sdk" + sub + " " + version + "\n"
		bad := strings.Replace(good, line, "", 1)
		if bad == good {
			t.Fatalf("could not remove sdk%s", sub)
		}
		if err := CheckRemoteGoMod(bad, version); err == nil || !strings.Contains(err.Error(), "sdk"+sub+" ") {
			t.Errorf("sdk%s removed before tidy: %v, want a refusal naming the module", sub, err)
		}
	}
	replaced := strings.Replace(good, "require (", "replace github.com/mutex-solutions/aiops-platform/sdk => ../sdk\n\nrequire (", 1)
	if err := CheckRemoteGoMod(replaced, version); err == nil || !strings.Contains(err.Error(), "replace") {
		t.Errorf("a module with replace: %v, want a refusal naming replace", err)
	}
}

// Show the pre-tidy check red on the two recorded mutants of the first
// confirmation round: a rendered go.mod with sdk/kernel or sdk/testkit
// removed. A scratch copy of the template is rendered, never the worktree.
func TestExitHelperRemoteGoModRecordedMutants(t *testing.T) {
	repo, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(repo, "templates", "go", "go.mod.tmpl"))
	if err != nil {
		t.Fatal(err)
	}
	render := func(remote bool) string {
		mod := strings.ReplaceAll(string(src), "{{.Module}}", "acme/echo")
		mod = strings.ReplaceAll(mod, "{{.SDK}}", "v0.0.0-rc.1")
		for {
			i := strings.Index(mod, "{{- if .Remote}}")
			if i < 0 {
				break
			}
			j := strings.Index(mod[i:], "{{- end}}")
			block := mod[i+len("{{- if .Remote}}") : i+j]
			block = strings.TrimPrefix(block, "\n")
			block = strings.TrimSuffix(block, "\n")
			if remote {
				mod = mod[:i] + block + mod[i+j+len("{{- end}}"):]
			} else {
				mod = mod[:i] + mod[i+j+len("{{- end}}"):]
			}
		}
		return mod
	}
	good := render(true)
	if err := CheckRemoteGoMod(good, "v0.0.0-rc.1"); err != nil {
		t.Fatalf("rendered remote template is refused: %v\n%s", err, good)
	}
	for _, sub := range []string{"/kernel", "/testkit"} {
		line := "github.com/mutex-solutions/aiops-platform/sdk" + sub + " v0.0.0-rc.1\n"
		bad := strings.Replace(good, line, "", 1)
		if bad == good {
			t.Fatalf("the rendered module has no %s line", sub)
		}
		// The check from the first round accepted these; the new check refuses.
		oldAccepted := !strings.Contains(bad, "replace")
		for _, suffix := range []string{"", "/remote", "/remotehost"} {
			if !strings.Contains(bad, "github.com/mutex-solutions/aiops-platform/sdk"+suffix+" v0.0.0-rc.1\n") {
				oldAccepted = false
			}
		}
		if !oldAccepted {
			t.Fatalf("the recorded mutant without %s was not the one accepted before", sub)
		}
		if err := CheckRemoteGoMod(bad, "v0.0.0-rc.1"); err == nil {
			t.Errorf("the recorded mutant without %s passed the new check", sub)
		}
	}
}

// The runner prints a PASS line for each case it selected and passed. The
// three failing cases alone, as a filtered run leaves them, are not evidence
// that cancel ran and passed.
func TestExitHelperRunnerOutcomes(t *testing.T) {
	const good = "\x16=== RUN   TestSuites/stampers/cancel\n" +
		"\x16--- PASS: TestSuites/stampers/cancel (0.01s)\n" +
		"\x16--- PASS: TestSuites/stampers/release (0.01s)\n" +
		"\x16--- FAIL: TestSuites/stampers/register (0.01s)\n" +
		"\x16--- FAIL: TestSuites/stampers/stable (0.01s)\n" +
		"\x16--- FAIL: TestSuites/stampers/stamp (0.01s)\n"
	pass := []string{"cancel", "release"}
	fail := []string{"register", "stable", "stamp"}
	if err := CheckRunnerOutcomes(good, "stampers", pass, fail); err != nil {
		t.Fatalf("the five runner outcomes are refused: %v", err)
	}
	// A filtered run that ran only the three failing cases: the old report
	// was identical, and only the positive outcomes show the difference.
	const filtered = "=== RUN   TestSuites/stampers/register\n" +
		"--- FAIL: TestSuites/stampers/register (0.01s)\n" +
		"--- FAIL: TestSuites/stampers/stable (0.01s)\n" +
		"--- FAIL: TestSuites/stampers/stamp (0.01s)\n"
	if err := CheckRunnerOutcomes(filtered, "stampers", pass, fail); err == nil || !strings.Contains(err.Error(), "stampers/cancel") {
		t.Errorf("the filtered run: %v, want a refusal naming stampers/cancel", err)
	}
	// A skipped case is neither PASS nor FAIL, even with the same report.
	skipped := strings.Replace(good, "--- PASS: TestSuites/stampers/cancel", "--- SKIP: TestSuites/stampers/cancel", 1)
	if err := CheckRunnerOutcomes(skipped, "stampers", pass, fail); err == nil || !strings.Contains(err.Error(), "stampers/cancel") {
		t.Errorf("a skipped cancel: %v, want a refusal naming it", err)
	}
}

const pytestNode = "tests/test_acme_stamper_remote.py::test_conformance"

// P2 requires the generated case itself to pass; pytest exits zero with its
// only case skipped.
func TestExitHelperPytestPassed(t *testing.T) {
	const good = "=================================== test session starts ===================================\n" +
		"collected 1 item\n\n" +
		"tests/test_acme_stamper_remote.py .                                      [100%]\n\n" +
		"===================================== PASSES =====================================\n" +
		"=================================== short test summary info ===================================\n" +
		"PASSED tests/test_acme_stamper_remote.py::test_conformance\n" +
		"============================== 1 passed in 0.42s ==============================\n"
	if err := CheckPytestPassed(good, pytestNode); err != nil {
		t.Fatalf("a passing generated test is refused: %v", err)
	}
	const skipped = "tests/test_acme_stamper_remote.py s                                      [100%]\n" +
		"============================== 1 skipped in 0.01s ==============================\n"
	if err := CheckPytestPassed(skipped, pytestNode); err == nil || !strings.Contains(err.Error(), "1 passed") {
		t.Errorf("the recorded skipped run: %v, want a refusal naming the missing passed", err)
	}
	mixed := "PASSED tests/test_acme_stamper_remote.py::test_conformance\n" +
		"============================== 1 passed, 1 skipped in 0.42s ==============================\n"
	if err := CheckPytestPassed(mixed, pytestNode); err == nil || !strings.Contains(err.Error(), "skipped") {
		t.Errorf("a mixed run: %v, want a refusal naming skipped", err)
	}
	if err := CheckPytestPassed("============================== 1 passed in 0.42s ==============================\n", pytestNode); err == nil {
		t.Error("a summary without the PASSED case line passed")
	}
}

// P2 accepts only the fixed generated node id of acme/stamper-remote, not any
// other test that pytest reports as PASSED under tests/.
func TestExitHelperPytestPassedExactNode(t *testing.T) {
	const wrongNode = "=================================== short test summary info ===================================\n" +
		"PASSED tests/test_other.py::test_conformance\n" +
		"============================== 1 passed in 0.42s ==============================\n"
	if err := CheckPytestPassed(wrongNode, pytestNode); err == nil {
		t.Fatal("a pass of another test node was accepted")
	}
	wrongName := "PASSED tests/test_acme_stamper_remote.py::test_other\n" +
		"============================== 1 passed in 0.42s ==============================\n"
	if err := CheckPytestPassed(wrongName, pytestNode); err == nil {
		t.Fatal("a pass of another test function in the generated file was accepted")
	}
	suffixed := "PASSED tests/test_acme_stamper_remote.py::test_conformance extra\n" +
		"============================== 1 passed in 0.42s ==============================\n"
	if err := CheckPytestPassed(suffixed, pytestNode); err == nil {
		t.Fatal("a PASSED line with extra text after the node id was accepted")
	}
}

// A runtime that verify leaves as it found it has no added container,
// network or image entry; one left behind or one wrongly removed differs.
func TestExitHelperDiffLines(t *testing.T) {
	before := []string{"c1 exit-kernel", "n1 none", "sha256:aa repo@sha256:bb"}
	if added, removed := DiffLines(before, before); len(added) != 0 || len(removed) != 0 {
		t.Errorf("unchanged runtime differs: added %v, removed %v", added, removed)
	}
	after := append([]string{"c2 unit-container", "n2 unit-network"}, before...)
	added, removed := DiffLines(before, after)
	if !slices.Equal(added, []string{"c2 unit-container", "n2 unit-network"}) || len(removed) != 0 {
		t.Errorf("left objects: added %v, removed %v; want the container and network named", added, removed)
	}
	added, removed = DiffLines(before, before[1:])
	if len(added) != 0 || !slices.Equal(removed, []string{"c1 exit-kernel"}) {
		t.Errorf("a removed object: added %v, removed %v", added, removed)
	}
}

// The D2 rollback line is held to the exact denial reason of row 5 and no
// start command; a command appended inside or after the reason is refused.
func TestExitHelperRollbackRow(t *testing.T) {
	const row = "echo-major7:echo"
	const reason = "gate check 3: no common major: the kernel speaks [0], the plugin [7]"
	const good = "aiopsctl: plugin enable: operations: the submission does not show the change: rolled back at generation 12: " +
		"row " + row + " fail: " + reason + "; rolled back to generation 11\n"
	if err := CheckRollbackRow(good, row, reason); err != nil {
		t.Fatalf("the row 5 line is refused: %v", err)
	}
	inside := strings.Replace(good, reason, reason+`: run "aiopsctl plugin start acme/echo-major7"`, 1)
	if err := CheckRollbackRow(inside, row, reason); err == nil || !strings.Contains(err.Error(), "want") {
		t.Errorf("a command inside the reason: %v, want a refusal of the reason", err)
	}
	after := strings.Replace(good, "rolled back to generation 11", `rolled back to generation 11: run "aiopsctl plugin start acme/echo-major7"`, 1)
	if err := CheckRollbackRow(after, row, reason); err == nil || !strings.Contains(err.Error(), "start command") {
		t.Errorf("a command after the reason: %v, want a refusal naming the command", err)
	}
	// Row 3 keeps its exact command in the reason.
	const row3 = `the instance of acme/echo did not answer: run "aiopsctl plugin start acme/echo"`
	line3 := "aiopsctl: plugin enable: operations: the submission does not show the change: rolled back at generation 3: " +
		"row echo:echo fail: " + row3 + "; rolled back to generation 2\n"
	if err := CheckRollbackRow(line3, "echo:echo", row3); err != nil {
		t.Errorf("the row 3 line with its start command: %v", err)
	}
}

// The rewritten manifest is refused at check 5 before any step, so the
// copies fixture's log must hold no GET of the image manifest even though
// the artifact manifest and its referrers were fetched.
func TestExitHelperImageGraphReads(t *testing.T) {
	paths := []string{
		"/v2/acme/echo/manifests/sha256:" + strings.Repeat("a", 64),
		"/v2/acme/echo/blobs/sha256:" + strings.Repeat("b", 64),
		"/v2/acme/echo/blobs/sha256:" + strings.Repeat("c", 64),
	}
	good := "127.0.0.1:41000\n" +
		"GET /v2/acme/echo/manifests/sha256:" + strings.Repeat("d", 64) + "\n" +
		"GET /v2/acme/echo/referrers/sha256:" + strings.Repeat("d", 64) + "\n" +
		"GET /v2/acme/echo/manifests/sha256:" + strings.Repeat("e", 64) + "\n"
	if got := ImageGraphReads(good, paths); len(got) != 0 {
		t.Errorf("the check-5 refusal log requests the image graph %v", got)
	}
	bad := good +
		"GET " + paths[0] + "\n" +
		"GET " + paths[1] + "\n" +
		"GET " + paths[2] + " extra\n"
	want := slices.Sorted(slices.Values(paths))
	if got := ImageGraphReads(bad, paths); !slices.Equal(got, want) {
		t.Errorf("the image graph GETs: %v, want manifest, config and layer", got)
	}
	for _, p := range paths {
		if got := ImageGraphReads("HEAD "+p+"\n", paths); len(got) != 0 {
			t.Errorf("a HEAD of %s counted as GET: %v", p, got)
		}
	}
}

// In D2 no session stream opens: the instance ends the incompatible
// connection without ending a session, and the kernel fails the handshake
// before any activation or session step.
func TestExitHelperNoSessionOpened(t *testing.T) {
	const instanceGood = "time=2026-12-15T00:00:00Z level=INFO msg=\"the kernel\" name=aiops-kernel fingerprint=abc\n" +
		"time=2026-12-15T00:00:00Z level=INFO msg=\"accepted a Hello\" peer=abc majors=\"[0]\"\n" +
		"time=2026-12-15T00:00:00Z level=WARN msg=\"no common major\" kernel=\"[0]\" plugin=\"[7]\"\n" +
		"time=2026-12-15T00:00:00Z level=INFO msg=\"the connection ended after incompatible majors\"\n"
	const kernelGood = "time=2026-12-15T00:00:00Z level=INFO msg=\"kernelside: the Hello of a plugin\" plugin=acme/echo-major7 majors=\"[7]\"\n" +
		"time=2026-12-15T00:00:00Z level=WARN msg=\"kernelside: no common major\" plugin=acme/echo-major7 kernel=\"[0]\" peer=\"[7]\"\n" +
		"time=2026-12-15T00:00:00Z level=ERROR msg=\"the handshake or the session with a remote instance failed: the proxy fails\" step=handshake endpoint=127.0.0.1:7443 reason=\"gate check 3: no common major: the kernel speaks [0], the plugin [7]\"\n"
	if err := CheckNoSessionOpened(instanceGood, kernelGood); err != nil {
		t.Fatalf("the D2 logs are refused: %v", err)
	}
	// A session that the host accepted and the kernel ended with Bye.
	withSession := instanceGood + "time=2026-12-15T00:00:00Z level=INFO msg=\"the kernel ended the session\" code=FailedPrecondition reason=gate-check-3\n"
	if err := CheckNoSessionOpened(withSession, kernelGood); err == nil || !strings.Contains(err.Error(), "session") {
		t.Errorf("an instance session end: %v, want a refusal naming the session", err)
	}
	// A kernel log whose failure came at a session or activation step.
	late := strings.Replace(kernelGood, "step=handshake", "step=session", 1)
	if err := CheckNoSessionOpened(instanceGood, late); err == nil || !strings.Contains(err.Error(), "step=session") {
		t.Errorf("a failure at step=session: %v", err)
	}
	// A handshake failure with another reason (the protocol refusal of a
	// session stream opened early) is not the no-common-major handshake.
	protocol := strings.ReplaceAll(kernelGood, "no common major", "the remote protocol")
	if err := CheckNoSessionOpened(instanceGood, protocol); err == nil || !strings.Contains(err.Error(), "no common major") {
		t.Errorf("a protocol refusal in the kernel log: %v", err)
	}
}
