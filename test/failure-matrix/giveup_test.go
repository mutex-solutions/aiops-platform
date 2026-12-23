// SPDX-License-Identifier: Apache-2.0

package failurematrix

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	telemetryprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/telemetry-probe"
)

// The cells of "An infrastructure provider fails" run on a toy row. Here restart-policy
// gives up on a provider that a site has, whose Apply fails on every retry, and the process
// exits with code 5: sql-postgres without its credential file, and http-server whose
// address another listener has (ADR-064 decisions 40 and 43). Each comes back from a restart
// before that, so what the next one meets is the fault alone.
func TestGiveUpOnARealProvider(t *testing.T) {
	bin := harness.Binary(t)
	for _, tc := range []struct {
		plugin, patch string
		env           func(t *testing.T) (environ []string, config string) // config is what the reference of the row reads
		fault         func(t *testing.T, file string)
		rows          []string // ACTIVE before the fault
	}{
		{"sql-postgres", "giveup.sql.yml", func(t *testing.T) ([]string, string) {
			db := newKernelDB(t)
			dsn, _ := strings.CutPrefix(db.env[0], "AIOPS_REF_KERNDB=")
			return db.env[1:], dsn
		}, func(t *testing.T, file string) {
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
		}, []string{"provider", "probe"}},
		{"http-server", "giveup.http.yml", func(*testing.T) ([]string, string) { return nil, "127.0.0.1:0" },
			func(t *testing.T, file string) {
				taken, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = taken.Close() })
				if err := os.WriteFile(file, []byte(taken.Addr().String()), 0o600); err != nil {
					t.Fatal(err)
				}
			}, []string{"provider"}},
	} {
		t.Run(tc.plugin, func(t *testing.T) {
			refs := t.TempDir()
			file := filepath.Join(refs, "provider")
			env, config := tc.env(t)
			if err := os.WriteFile(file, []byte(config), 0o600); err != nil {
				t.Fatal(err)
			}
			proc, err := harness.Start(t, bin, harness.Options{Env: env, RefsDir: refs, Patches: []string{harness.PatchFile(tc.patch)}})
			if err != nil {
				t.Fatal(err)
			}
			defer proc.Release()
			restart := func() {
				t.Helper()
				at := filepath.Join(proc.RunDir(), telemetryprobe.Restart)
				if err := errors.Join(os.WriteFile(at+".tmp", []byte("provider"), 0o600), os.Rename(at+".tmp", at)); err != nil {
					t.Fatal(err)
				}
			}
			active := func(what string, also func(harness.Snapshot) bool) harness.Snapshot {
				t.Helper()
				s, ok := proc.Until(cellBudget, func(s harness.Snapshot) bool {
					return s.Running() && s.State.Ready && s.RowState("restarter") == "ACTIVE" && also(s) &&
						!slices.ContainsFunc(tc.rows, func(id string) bool { return s.RowState(id) != "ACTIVE" })
				})
				if !ok {
					t.Fatalf("not reached: %s: %s\n%s", what, status(s), s.Output)
				}
				return s
			}
			active("a healthy process", func(harness.Snapshot) bool { return true })
			restart()
			active("a provider that comes back from a restart", func(harness.Snapshot) bool {
				_, err := os.Stat(filepath.Join(proc.RunDir(), telemetryprobe.Restart))
				return errors.Is(err, fs.ErrNotExist) // the restart is done
			})
			tc.fault(t, file)
			restart()
			s, ended := proc.Until(cellBudget, func(s harness.Snapshot) bool { return s.Exited })
			if !ended || s.Code != boot.ExitGaveUp {
				t.Fatalf("exited %t with code %d, want %d\n%s", ended, s.Code, boot.ExitGaveUp, s.Output)
			}
			// The fourth failure in the window, past the three that are retried.
			if !slices.ContainsFunc(strings.Split(s.Output, "\n"), func(line string) bool {
				return strings.Contains(line, "msg=fiber.gave-up ") && logField(line, "plugin=aiops/"+tc.plugin) && logField(line, "failures=4") && logField(line, "infrastructure=true") &&
					strings.Contains(line, " error=") && !strings.Contains(line, " error=<nil>")
			}) {
				t.Errorf("no give-up on aiops/%s, an infrastructure provider, at its fourth failure, with its error:\n%s", tc.plugin, s.Output)
			}
		})
	}
}

// The patches give restart-policy the infrastructure keys that aiops-core ships, so that
// the case gives up on what a site gives up on.
func TestGiveUpHasTheShippedInfrastructure(t *testing.T) {
	keys := regexp.MustCompile(`infrastructure: \[([^\]]*)\]`)
	shipped, err := fs.ReadFile(dist.Shipped(), "bundles/aiops-core/bundle.yaml")
	if err != nil {
		t.Fatal(err)
	}
	want := keys.FindSubmatch(shipped)
	if want == nil {
		t.Fatal("restart-policy of aiops-core lists no infrastructure keys")
	}
	for _, patch := range []string{"giveup.sql.yml", "giveup.http.yml"} {
		b, err := os.ReadFile(harness.PatchFile(patch))
		if got := keys.FindSubmatch(b); err != nil || got == nil || string(got[1]) != string(want[1]) {
			t.Errorf("%s: %q, %v, want %q", patch, got, err, want[1])
		}
	}
}
