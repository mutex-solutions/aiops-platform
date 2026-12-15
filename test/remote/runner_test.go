// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"bytes"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

// checkRunnerObligations runs the release's remote runner on the unchanged
// Python stub and reads its own stdout and report, apart from plugin check:
// cancel and release passed, the three obligations the stubs fail failed,
// no case skipped, and no attestation was made (ADR-041 decision 33;
// §4 (bs) 3).
func checkRunnerObligations(t *testing.T, x *exitenv.Exit, py *exitenv.Machine, dir string) {
	t.Helper()
	run, err := os.MkdirTemp("", "aiops-p1-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(run) })
	if err := os.MkdirAll(filepath.Join(run, "socket"), 0o700); err != nil {
		t.Fatal(err)
	}
	exitenv.Write(t, filepath.Join(run, "plugin.yaml"), exitenv.Read(t, filepath.Join(dir, "plugin.yaml")))
	exitenv.Write(t, filepath.Join(run, "distribution.yaml"), string(x.Manifest))
	bin := filepath.Join(run, builder.RemoteBinary+".test")
	compileRunner(t, x, bin)

	sock := filepath.Join(run, "socket", "plugin.sock")
	python := filepath.Join(py.Root, "venv", "bin", "python")
	plugin := exec.Command(python, "-m", "acme_stamper_remote")
	plugin.Dir = dir
	plugin.Env = replaceEnv(os.Environ(), "AIOPS_REMOTE_LISTEN="+sock, "PYTHONDONTWRITEBYTECODE=1")
	plugin.Env = dropEnv(plugin.Env, "AIOPS_REMOTE_CREDENTIALS")
	plugin.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	plugin.WaitDelay = 2 * time.Second
	var pluginOut bytes.Buffer
	plugin.Stdout, plugin.Stderr = &pluginOut, &pluginOut
	if err := plugin.Start(); err != nil {
		t.Fatalf("start the Python stub: %v", err)
	}
	exited := make(chan struct{})
	go func() { _ = plugin.Wait(); close(exited) }()
	stop := func() {
		if plugin.Process != nil {
			_ = syscall.Kill(-plugin.Process.Pid, syscall.SIGKILL)
		}
		<-exited
	}
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(sock); err == nil {
			break
		}
		select {
		case <-exited:
			t.Fatalf("the Python stub ended before it listened on %s: %s", sock, pluginOut.String())
		default:
		}
		if time.Now().After(end) {
			stop()
			t.Fatalf("the Python stub did not listen on %s within 30s: %s", sock, pluginOut.String())
		}
	}
	defer stop()

	cmd := exec.CommandContext(t.Context(), bin, "-test.count=1", "-test.run=^TestSuites$/^stampers$")
	cmd.Env = replaceEnv(os.Environ(), "AIOPS_REMOTE_RUN="+run)
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 {
		t.Fatalf("the runner on the stub: %v, exit %v\n%s", err, cmd.ProcessState, out)
	}
	pass := []string{"cancel", "release"}
	fail := []string{"register", "stable", "stamp"}
	if err := exitenv.CheckRunnerOutcomes(string(out), "stampers", pass, fail); err != nil {
		t.Errorf("the remote runner stdout: %v\n%s", err, out)
	}
	var rep launch.SuiteReport
	raw, rerr := os.ReadFile(filepath.Join(run, "report.json"))
	if rerr == nil {
		rerr = json.Unmarshal(raw, &rep)
	}
	if rerr != nil || len(rep.Definitions) != 1 || rep.Definitions[0].Name != "stampers" ||
		len(rep.Definitions[0].Skipped) != 0 || len(rep.Definitions[0].Failed) != 3 {
		t.Fatalf("the runner report: %+v, %v\n%s", rep, rerr, out)
	}
}

// The host runs this copy of the runner, not the one shipped in the release.
// Check the built binary, not just the flags of the outer test (ADR-063
// decision 37, G5-D23).
func TestExitHelperRunnerIsRaceBuilt(t *testing.T) {
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := os.ReadFile(filepath.Join(repo, "test", "dist", "distribution.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), builder.RemoteBinary+".test")
	compileRunner(t, &exitenv.Exit{Repo: repo, Manifest: manifest}, bin)
	info, err := buildinfo.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	expectfail.Run(t, "compileRunner drops the race flag from the host-side P1 runner", func(t testing.TB) {
		for _, setting := range info.Settings {
			if setting.Key == "-race" && setting.Value == "true" {
				return
			}
		}
		t.Error("the host-side P1 runner was built without -race")
	})
}

// compileRunner builds suites/runtime-remote.test from the repository of
// the exit against the release's signed manifest, as the release build
// writes it into aiopsctl (builder.RemoteSuiteTest; ADR-044 decision 44).
func compileRunner(t *testing.T, x *exitenv.Exit, out string) {
	t.Helper()
	d, err := boot.ReadDistribution("the test release", x.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	src, err := builder.RemoteSuiteTest(d)
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	file := filepath.Join(tmp, "remote_test.go")
	overlay := filepath.Join(tmp, "overlay.json")
	ovl, _ := json.Marshal(map[string]any{"Replace": map[string]string{
		filepath.Join(x.Repo, "suites", builder.RemoteBinary, "remote_test.go"): file,
	}})
	if err := errors.Join(os.WriteFile(file, src, 0o600), os.WriteFile(overlay, ovl, 0o600)); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "go", "test", "-c", "-vet=off", "-tags=grpcnotrace", "-overlay", overlay,
		"-o", out, "./suites/"+builder.RemoteBinary)
	cmd.Dir = x.Repo
	cmd.Env = replaceEnv(os.Environ(), "GOFLAGS=-mod=readonly -tags=grpcnotrace", "GOWORK=off")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile the remote runner: %v\n%s", err, b)
	}
}

// replaceEnv returns env with each key assigned value, replacing an earlier
// assignment of the same key.
func replaceEnv(env []string, kv ...string) []string {
	out := append([]string(nil), env...)
	for _, e := range kv {
		k, _, _ := cutEnv(e)
		out = dropEnv(out, k)
		out = append(out, e)
	}
	return out
}

func dropEnv(env []string, keys ...string) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		k, _, _ := cutEnv(e)
		if !containsString(keys, k) {
			out = append(out, e)
		}
	}
	return out
}

func cutEnv(e string) (string, string, bool) {
	for i := 0; i < len(e); i++ {
		if e[i] == '=' {
			return e[:i], e[i+1:], true
		}
	}
	return e, "", false
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
