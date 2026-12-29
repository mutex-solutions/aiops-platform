// SPDX-License-Identifier: Apache-2.0

package deploy_test

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
)

const (
	confirmerIssuer = "https://login.example.org"
	confirmersMark  = " # prepare.sh writes this line\n"
)

func prepareConfirmersSite(t *testing.T) (home string, prepare func(...string) string) {
	t.Helper()
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl is not installed")
	}
	home, state, _ := site(t)
	t.Setenv("PATH", filepath.Join(filepath.Dir(home), "bin")+":"+os.Getenv("PATH"))
	read(t, selfHost+"/prepare.sh")
	return home, func(more ...string) string {
		t.Helper()
		args := []string{"--bootstrap", bootstrapFile, "--platform-health", "none"}
		out, err := prepared(t, home, state, append(args, more...)...)
		if err != nil {
			t.Fatalf("prepare.sh: %v\n%s", err, out)
		}
		return out
	}
}

func composeConfirmers(t *testing.T, home string, want ...string) {
	t.Helper()
	got, err := boot.ReadTrust(os.DirFS(home))
	if err != nil || !slices.Equal(got.Confirmers, want) {
		t.Fatalf("confirmers are %v, want %v; trust read: %v", got.Confirmers, want, err)
	}
}

func TestPrepareWritesReplacesAndRemovesOnlyItsConfirmers(t *testing.T) {
	home, prepare := prepareConfirmersSite(t)
	file := filepath.Join(home, "trust.yaml")
	people := []string{"--issuer", confirmerIssuer, "--admin", "ann"}
	prepare(people...)
	if _, err := os.Stat(file); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("without confirmers, trust.yaml should not exist: %v", err)
	}

	prepare(append(people, "--approver", "zed", "--approver", "bob", "--platform-admin", "bob", "--platform-admin", "amy")...)
	composeConfirmers(t, home, confirmerIssuer+"#amy", confirmerIssuer+"#bob", confirmerIssuer+"#zed")
	if stat, err := os.Stat(file); err != nil || stat.Mode().Perm() != 0o600 {
		t.Fatalf("new trust.yaml has mode %v, want 0600: %v", stat, err)
	}
	before := read(t, file)
	if strings.Count(before, confirmersMark) != 1 {
		t.Fatalf("trust.yaml has not one line of the script:\n%s", before)
	}
	prepare()
	if got := read(t, file); got != before {
		t.Fatalf("a run without --issuer changed trust.yaml:\n%s", got)
	}

	const replacement = "https://other.example.org"
	prepare("--issuer", replacement, "--admin", "ann", "--approver", "cal")
	composeConfirmers(t, home, replacement+"#cal")
	if got := read(t, file); strings.Count(got, confirmersMark) != 1 {
		t.Fatalf("the next run did not replace the line:\n%s", got)
	}
	prepare("--issuer", "none")
	if _, err := os.Stat(file); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a file that says nothing any more should go: %v", err)
	}
	prepare(append(people, "--approver", "bob")...)
	prepare(people...)
	composeConfirmers(t, home)
}

func TestPrepareLeavesHandWrittenConfirmersAlone(t *testing.T) {
	home, prepare := prepareConfirmersSite(t)
	file := filepath.Join(home, "trust.yaml")
	const original = "# Owners set trust here.  \r\nadditions: off\r\nconfirmers: ['https://login.example.org#release']"
	if err := os.WriteFile(file, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--issuer", confirmerIssuer, "--admin", "ann", "--approver", "bob"},
		{"--issuer", "none"},
	} {
		if out := prepare(args...); !strings.Contains(out, "it stays as it is") {
			t.Errorf("prepare.sh did not say it kept the confirmers:\n%s", out)
		}
		if got := read(t, file); got != original {
			t.Errorf("prepare.sh changed an operator's trust.yaml:\n%q", got)
		}
		composeConfirmers(t, home, confirmerIssuer+"#release")
	}
}

// What else stands in the file stays byte for byte. That trust add keeps the line of the script is a test of internal/trust.
func TestPrepareKeepsTheRestOfTheFile(t *testing.T) {
	home, prepare := prepareConfirmersSite(t)
	file := filepath.Join(home, "trust.yaml")
	people := []string{"--issuer", confirmerIssuer, "--admin", "ann"}
	prepare(append(people, "--approver", "bob")...)
	const rest = "# reviewed each quarter\nadditions: one-person  \n"
	if err := os.WriteFile(file, []byte(rest+read(t, file)), 0o600); err != nil {
		t.Fatal(err)
	}
	prepare(append(people, "--platform-admin", "cal")...)
	composeConfirmers(t, home, confirmerIssuer+"#cal")
	prepare("--issuer", "none")
	if got := read(t, file); got != rest {
		t.Fatalf("the removal changed other bytes:\ngot  %q\nwant %q", got, rest)
	}
}
