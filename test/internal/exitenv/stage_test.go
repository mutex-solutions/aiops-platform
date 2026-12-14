// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// Stage the same files the private daemon uses, without starting a daemon.
// A program in the fixture must be a private file, not a link to the cache.
func TestExitnetStagesOnlyTheFourRuntimePrograms(t *testing.T) {
	repo, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	bin := NewExit(t, repo, "").Exitnet()
	dir := t.TempDir()
	for _, sub := range []string{"pinned", "bin"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range append([]string{"unrelated"}, RuntimePrograms...) {
		if err := os.WriteFile(filepath.Join(dir, "pinned", name), []byte("fixture: "+name), 0o555); err != nil {
			t.Fatal(err)
		}
	}
	stage := func() error {
		cmd := exec.CommandContext(t.Context(), bin, "stage")
		cmd.Dir = dir
		return cmd.Run()
	}
	expectfail.Run(t, "exitenv: exitnet does not stage private runtime programs for the nested engine", func(t testing.TB) {
		if err := stage(); err != nil {
			t.Fatalf("stage the pinned programs: %v", err)
		}
		entries, err := os.ReadDir(filepath.Join(dir, "bin"))
		if err != nil || len(entries) != 4 {
			t.Fatalf("staged files: %v, %v", entries, err)
		}
		for _, name := range []string{"dockerd", "containerd", "containerd-shim-runc-v2", "runc"} {
			src, dst := filepath.Join(dir, "pinned", name), filepath.Join(dir, "bin", name)
			a, err := os.Stat(src)
			if err != nil {
				t.Fatal(err)
			}
			b, err := os.Lstat(dst)
			if err != nil || !b.Mode().IsRegular() || b.Mode().Perm() != 0o755 || os.SameFile(a, b) {
				t.Fatalf("%s: expected a private, executable, byte-identical file: %v, %v", name, b, err)
			}
			if data, err := os.ReadFile(dst); err != nil || string(data) != "fixture: "+name {
				t.Errorf("the copy of %s differs from its input: %v", name, err)
			}
		}
		if stage() == nil {
			t.Error("staging over an existing program must fail")
		}
	})
}
