// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/managertest"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// installable returns the environment of a home that trusts the test distribution, whose
// dev and cli profiles compose with the test distribution's required set, and the
// layout of the echo pack signed by an author whom the home trusts for acme/*.
func installable(t *testing.T) (env map[string]string, layout string) {
	t.Helper()
	home, work := filepath.Join(t.TempDir(), "home"), t.TempDir()
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	trusted.Write(t, home, testdist.Signed)
	err := writeFiles(home, map[string]string{
		"profiles/dev/aiops.patch.yml": noExecutor + "- insert:\n    - {id: spine, plugin: aiops-test/toy-spine, roles: [api], config: {workers: 2}}\n" +
			"    - {id: store, plugin: aiops-test/toy-provider, roles: [api]}\n    - {id: dispatch, plugin: aiops/example-dispatch, roles: [api]}\n",
		"profiles/cli/profile.yaml": "bundles: [aiops-core, aiops-cli, toys]\n",
		"bundles/toys/bundle.yaml":  "- insert:\n    - {id: spine, plugin: aiops-test/toy-spine, config: {workers: 2}}\n    - {id: store, plugin: aiops-test/toy-provider}\n",
	})
	if err == nil {
		err = writeFiles(work, echoPack)
	}
	if err != nil {
		t.Fatal(err)
	}
	env = map[string]string{"PWD": work, "AIOPS_HOME": home, "AIOPS_KEY_PASSWORD": "test"}
	for _, args := range [][]string{{"key", "generate", "author"}, {"trust", "add", "author.pub", "--ids", "acme/*"},
		{"plugin", "pack", "--out", "out"}, {"plugin", "sign", "--key", "author.key", "--out", "out"}} {
		if r := doTest(t, env, standIns, args...); r.code != 0 {
			t.Fatalf("%q: exit %d\n%s", args, r.code, r.errOut)
		}
	}
	return env, filepath.Join(work, "out")
}

// homeTree returns every regular file of home by slash path with its content, but
// write.lock and run/, which the process and the lock own.
func homeTree(t *testing.T, home string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(home, p)
		switch {
		case err != nil:
			return err
		case d.IsDir() && rel == reload.RunDir:
			return filepath.SkipDir
		case d.IsDir() || rel == "write.lock":
			return nil
		}
		b, err := os.ReadFile(p)
		out[filepath.ToSlash(rel)] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// An install, as a process of its own, that a kill or an interrupt stops while it waits for the final
// result of the process that runs dev, which took its request. aiopsctl has written nothing of the
// profile then, so the process alone decides on the files (ADR-067 decision 2): the interrupted one
// exits 1 with verdict-unknown (ADR-062 decision 11), and what the killed one left under incoming/
// goes with the next install.
func TestAnInstallKilledOrInterruptedLeavesTheProfileToTheProcess(t *testing.T) {
	for _, killed := range []bool{true, false} {
		t.Run(map[bool]string{true: "killed", false: "interrupted"}[killed], func(t *testing.T) {
			if apart(t) {
				return
			}
			env, layout := installable(t)
			home, sent := env["AIOPS_HOME"], make(chan struct{}, 2)
			managertest.Serve(t, home, managertest.Holds(func() { sent <- struct{}{} }, pluginmanager.Answer{Result: &wire.Result{ID: 3, Status: reload.Queued}}))
			before := homeTree(t, home)
			install := func() (*exec.Cmd, *bytes.Buffer) {
				t.Helper()
				var errOut bytes.Buffer
				cmd := ctl(t, env, "plugin", "install", layout, "--profile", "dev")
				cmd.Stderr = &errOut
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				select {
				case <-sent:
				case <-time.After(2 * time.Minute):
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
					t.Fatalf("the install asked for nothing:\n%s", errOut.String())
				}
				return cmd, &errOut
			}
			if killed {
				cmd, _ := install()
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				if left := artifacts(t, home); len(left) != 1 {
					t.Errorf("a killed install left %q under incoming/", left)
				}
			}
			time.Sleep(100 * time.Millisecond) // the line with the id is read
			cmd, errOut := install()
			time.Sleep(time.Second)
			if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
				t.Fatal(err)
			}
			var ee *exec.ExitError
			if err := cmd.Wait(); !errors.As(err, &ee) || ee.ExitCode() != 1 || !strings.Contains(errOut.String(), "interrupted") || !strings.Contains(errOut.String(), "verdict-unknown") {
				t.Errorf("the interrupted install: %v; want exit 1, interrupted, verdict-unknown\n%s", err, errOut.String())
			}
			if left := artifacts(t, home); len(left) != 0 {
				t.Errorf("incoming/ holds %q", left)
			}
			after := homeTree(t, home)
			maps.DeleteFunc(after, func(p, _ string) bool { return strings.HasPrefix(p, "operator/") || p == "incoming/.lock" })
			if !maps.Equal(after, before) {
				t.Errorf("aiopsctl changed the home from %v to %v", slices.Sorted(maps.Keys(before)), slices.Sorted(maps.Keys(after)))
			}
		})
	}
}

// artifacts are the directories under incoming/ of home.
func artifacts(t *testing.T, home string) (out []string) {
	t.Helper()
	es, err := os.ReadDir(filepath.Join(home, "incoming"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}
