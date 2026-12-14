// SPDX-License-Identifier: Apache-2.0

package recomposition

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	launcher "github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/plugins/operations"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// The test distribution gives the handshake 700 ms. With --limits shortening
// the load to 500 ms, the proxy must still report the unanswered handshake
// before the kernel ends Apply (ADR-041 decisions 16 and 18). Observe the
// report and the settled row, not how quickly the test process was scheduled.
func TestRemoteLoadUsesTheLimitsFile(t *testing.T) {
	bin := harness.Binary(t)
	const id = "example/echoer-remote"
	dir := filepath.Join("..", "..", "examples", "echoer-remote")
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	d, err := launcher.ReadDistribution("distribution.yaml", harness.Signed)
	if err != nil {
		t.Fatal(err)
	}
	served := d.Serves.Definitions["echoers"]
	if len(served) != 1 {
		t.Fatalf("expected one served major of echoers, got %v", served)
	}
	echo := served[0]
	a := trusted.Artifact{Manifest: read("plugin.yaml"), Bundle: read("bundle.yaml"),
		Definitions: fmt.Sprintf(`{"echoers":{"version":%q,"suite":%d}}`, echo.Version, echo.Suite)}
	rows := filepath.Join(t.TempDir(), "rows.yml")
	patch := strings.Replace(remoteRows, "echo:e1", "echoer-remote:echoer-remote", 1) + "}\n"
	if err := os.WriteFile(rows, []byte(patch), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, load := range []string{"1s", "500ms"} {
		t.Run(load, func(t *testing.T) {
			// The listener accepts TCP connections but never answers the handshake.
			l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			p, err := harness.Start(t, bin, harness.Options{Context: t.Context(), Patches: []string{rows},
				Limits: "loadDeadline: " + load + "\n", Install: func(home string) error {
					if err := trusted.RemoteRow(t, home, "smoke", a); err != nil {
						return err
					}
					if err := operations.Pair(t.Context(), home, id); err != nil {
						return err
					}
					if err := os.MkdirAll(filepath.Join(home, "profiles", "smoke"), 0o755); err != nil {
						return err
					}
					if err := os.WriteFile(filepath.Join(home, "profiles", "smoke", "profile.yaml"), []byte("bundles: [smoke, "+id+"]\n"), 0o644); err != nil {
						return err
					}
					table := fmt.Sprintf(`{"tableVersion":1,"endpoints":[{"name":%q,"address":%q,"attempt":"%032x"}]}`, id, l.Addr().String(), 1)
					return os.WriteFile(filepath.Join(home, "sidecars.json"), []byte(table), 0o600)
				}})
			if err != nil {
				t.Fatal(err)
			}
			defer p.Release()
			if err := l.SetDeadline(time.Now().Add(budget)); err != nil {
				t.Fatal(err)
			}
			conn, err := l.AcceptTCP()
			if err != nil {
				t.Fatalf("no dial to the instance: %v\n%s", err, p.Output())
			}
			defer conn.Close()
			// The launcher and test-state publish independently. Do not
			// mistake the last LOADING sample for the settled state.
			const timeout = "load deadline: context deadline exceeded"
			const rowID = "echoer-remote:echoer-remote"
			s, ok := p.Until(budget, func(s harness.Snapshot) bool {
				return s.Running() && s.Status.Ready && s.State.Ready && s.RowState("sidecars-static") == "ACTIVE" &&
					(s.RowState(rowID) == "PENDING" || strings.Contains(s.Output, timeout))
			})
			if !ok {
				t.Fatalf("the process did not boot: %s", s.Output)
			}
			if p.Stop(10*time.Second) != launcher.ExitOK {
				t.Fatalf("the process did not stop cleanly: %s", p.Output())
			}
			check := func(t testing.TB) {
				if s.RowState(rowID) != "PENDING" || !strings.Contains(s.Output, "reported to sidecars") || strings.Contains(s.Output, timeout) {
					t.Errorf("load %s: row %s, want PENDING after a handshake report, not a kernel load timeout\n%s", load, s.RowState(rowID), s.Output)
				}
			}
			if load == "500ms" {
				expectfail.Run(t, "the proxy misses the shorter load deadline set by --limits (ADR-041 decision 16)", check)
			} else {
				check(t)
			}
		})
	}
}
