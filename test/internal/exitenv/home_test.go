// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// HomeKeeps must not hide changes under run/ or write.lock: only the known
// runtime files lose their content hash, and every other entry is compared.
func TestHomeKeeps(t *testing.T) {
	home := t.TempDir()
	run := filepath.Join(home, "run")
	if err := os.MkdirAll(run, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"trust.yaml":          "trust1",
		"write.lock":          "1000 plugin install\n",
		"run/status.json":     `{"phase":"ready"}`,
		"run/test-state.json": `{"generation":1}`,
	} {
		if err := os.WriteFile(filepath.Join(home, filepath.FromSlash(name)), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	before := HomeTree(t, home)
	// Legitimate volatility: the runtime files and the lock holder record
	// change, and an atomic write leaves a temporary file.
	for name, data := range map[string]string{
		"write.lock":           "2000 plugin enable\n",
		"run/status.json":      `{"phase":"ready","rows":[]}`,
		"run/test-state.json":  `{"generation":2}`,
		"run/.status.json.123": "temp",
	} {
		if err := os.WriteFile(filepath.Join(home, filepath.FromSlash(name)), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if diff := Changed(before, HomeTree(t, home)); len(diff) != 0 {
		t.Errorf("legitimate volatile changes differ: %v", diff)
	}
	// The recorded first-reproduction mutation added a new file under run/
	// and changed the volatile files; only the new file is a violation.
	if err := os.WriteFile(filepath.Join(run, "new.json"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if diff := Changed(before, HomeTree(t, home)); !slices.Equal(diff, []string{filepath.Join(run, "new.json")}) {
		t.Errorf("a new file under run/: changed %v, want only run/new.json", diff)
	}
	if err := os.Remove(filepath.Join(run, "new.json")); err != nil {
		t.Fatal(err)
	}
	// A non-volatile file still differs, and so do the existence and mode
	// of write.lock and of run/ itself.
	if err := os.WriteFile(filepath.Join(home, "trust.yaml"), []byte("trust2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if diff := Changed(before, HomeTree(t, home)); !slices.Equal(diff, []string{filepath.Join(home, "trust.yaml")}) {
		t.Errorf("trust.yaml changed: %v", diff)
	}
	if err := os.WriteFile(filepath.Join(home, "trust.yaml"), []byte("trust1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(home, "write.lock"), 0o644); err != nil {
		t.Fatal(err)
	}
	if diff := Changed(before, HomeTree(t, home)); !slices.Equal(diff, []string{filepath.Join(home, "write.lock")}) {
		t.Errorf("the mode of write.lock changed: %v", diff)
	}
	if err := os.Chmod(filepath.Join(home, "write.lock"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(run, 0o755); err != nil {
		t.Fatal(err)
	}
	if diff := Changed(before, HomeTree(t, home)); !slices.Equal(diff, []string{run}) {
		t.Errorf("the mode of run/ changed: %v", diff)
	}
	if err := os.Chmod(run, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(home, "write.lock")); err != nil {
		t.Fatal(err)
	}
	if diff := Changed(before, HomeTree(t, home)); !slices.Equal(diff, []string{filepath.Join(home, "write.lock")}) {
		t.Errorf("write.lock removed: %v", diff)
	}
}

// HomeAndDirs is the comparison of the S2a exit: it must keep the existence
// and mode of write.lock and of every entry under run/, and must not see the
// temporary file of an atomic write of one of HomeKeeps' run/ files.
func TestHomeAndDirs(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	run := filepath.Join(home, "run")
	if err := os.MkdirAll(run, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"trust.yaml":          "trust1",
		"write.lock":          "1000 plugin install\n",
		"run/status.json":     `{"phase":"ready"}`,
		"run/test-state.json": `{"generation":1}`,
	} {
		if err := os.WriteFile(filepath.Join(home, filepath.FromSlash(name)), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("note"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := HomeAndDirs(t, home, dir)
	if err := os.WriteFile(filepath.Join(run, ".status.json.123"), []byte("temp"), 0o600); err != nil {
		t.Fatal(err)
	}
	if diff := Changed(before, HomeAndDirs(t, home, dir)); len(diff) != 0 {
		t.Errorf("a temporary file of an atomic write under run/ is a change: %v", diff)
	}
	if err := os.Remove(filepath.Join(run, ".status.json.123")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(run, "status.json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if diff := Changed(before, HomeAndDirs(t, home, dir)); !slices.Equal(diff, []string{filepath.Join(run, "status.json")}) {
		t.Errorf("the mode of run/status.json changed: %v", diff)
	}
	if err := os.Chmod(filepath.Join(run, "status.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(home, "write.lock")); err != nil {
		t.Fatal(err)
	}
	if diff := Changed(before, HomeAndDirs(t, home, dir)); !slices.Equal(diff, []string{filepath.Join(home, "write.lock")}) {
		t.Errorf("write.lock removed: %v", diff)
	}
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if diff := Changed(before, HomeAndDirs(t, home, dir)); !slices.Equal(diff, []string{filepath.Join(home, "write.lock"), filepath.Join(dir, "note.txt")}) {
		t.Errorf("the extra dir changed: %v", diff)
	}
}

// Tree records the mode of a socket as "socket <mode>", so a mode change of
// run/reload.sock is a change in HomeTree while the socket has no content.
func TestHomeSocketMode(t *testing.T) {
	home := t.TempDir()
	run := filepath.Join(home, "run")
	if err := os.MkdirAll(run, 0o700); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(run, "reload.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	if err := os.Chmod(sock, 0o600); err != nil {
		t.Fatal(err)
	}
	before := HomeTree(t, home)
	if err := os.Chmod(sock, 0o660); err != nil {
		t.Fatal(err)
	}
	if v := before[sock]; !strings.HasPrefix(v, "socket ") || strings.Contains(v, "volatile") {
		t.Errorf("run/reload.sock is recorded as %q, want a socket mode and no content", v)
	}
	if diff := Changed(before, HomeTree(t, home)); !slices.Equal(diff, []string{sock}) {
		t.Errorf("the mode of run/reload.sock changed: %v, want %v", diff, []string{sock})
	}
}

// The example caller, a row that both exits enable, writes run/call.result.json through
// a temporary file and a rename (examples/caller); a step that writes nothing in the
// home leaves that result to the row, as it leaves status.json to the server (§4 (bt) 3).
func TestHomeKeepsTheResultOfTheCaller(t *testing.T) {
	home := t.TempDir()
	run := filepath.Join(home, "run")
	result := filepath.Join(run, "call.result.json")
	if err := os.MkdirAll(run, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(result, []byte(`{"reply":"a"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	before := HomeTree(t, home)
	tmp := filepath.Join(run, ".call.result.json.123")
	if err := os.WriteFile(tmp, []byte(`{"reply":"b"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if c := Changed(before, HomeTree(t, home)); len(c) != 0 {
		t.Errorf("a temporary file of the caller's result shows as a change: %v", c)
	}
	if err := os.Rename(tmp, result); err != nil {
		t.Fatal(err)
	}
	if c := Changed(before, HomeTree(t, home)); len(c) != 0 {
		t.Errorf("a new result of the caller shows as a change: %v", c)
	}
}

// VolatileHome leaves out only the temporary files that an atomic write of a run/
// file leaves: os.CreateTemp(dir, "."+name+".*") gives a decimal suffix, so a stray
// run/.status.json.bak is kept and shows as a change (§4 (bw)).
func TestHomeTempFileForm(t *testing.T) {
	home := t.TempDir()
	run := filepath.Join(home, "run")
	if err := os.MkdirAll(run, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(run, "status.json"), []byte(`{"phase":"ready"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	before := HomeTree(t, home)
	tmp := filepath.Join(run, ".status.json.123")
	if err := os.WriteFile(tmp, []byte(`{"phase":"draft"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if diff := Changed(before, HomeTree(t, home)); len(diff) != 0 {
		t.Errorf("a temporary file of an atomic write shows as a change: %v", diff)
	}
	if err := os.Remove(tmp); err != nil {
		t.Fatal(err)
	}
	bak := filepath.Join(run, ".status.json.bak")
	if err := os.WriteFile(bak, []byte(`{"phase":"old"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if diff := Changed(before, HomeTree(t, home)); !slices.Equal(diff, []string{bak}) {
		t.Errorf("a stray .status.json.bak: changed %v, want only %s", diff, bak)
	}
}

// The test-submit row writes run/submit.result.json through a temporary file and a
// rename (test/dist/plugins/testsubmit); a step that writes nothing in the home leaves
// that result to the row, as it leaves call.result.json to the caller (§4 (bw)).
func TestHomeKeepsTheResultOfSubmit(t *testing.T) {
	expectfail.Run(t, "HomeKeeps omits the result file that the test-submit row writes under run/", func(t testing.TB) {
		home := t.TempDir()
		run := filepath.Join(home, "run")
		result := filepath.Join(run, "submit.result.json")
		if err := os.MkdirAll(run, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(result, []byte(`{"ok":true,"id":1}`), 0o644); err != nil {
			t.Fatal(err)
		}
		before := HomeTree(t, home)
		tmp := filepath.Join(run, ".submit.result.json.123")
		if err := os.WriteFile(tmp, []byte(`{"ok":true,"id":2}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if c := Changed(before, HomeTree(t, home)); len(c) != 0 {
			t.Errorf("a temporary file of the submit result shows as a change: %v", c)
		}
		if err := os.Rename(tmp, result); err != nil {
			t.Fatal(err)
		}
		if c := Changed(before, HomeTree(t, home)); len(c) != 0 {
			t.Errorf("a new result of the submit row shows as a change: %v", c)
		}
	})
}
