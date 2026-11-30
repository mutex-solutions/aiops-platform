package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// TestMain runs main in a process of the test binary when
// TestASignalLeavesNoTemporaryDirectory starts one, with the compiler fetched from the
// URL it gives.
func TestMain(m *testing.M) {
	if url := os.Getenv("AIOPS_ADAPTERGEN_URL"); url != "" {
		compiler.url = url
		os.Args = []string{"adaptergen", os.Getenv("AIOPS_ADAPTERGEN_ROOT")}
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// An interrupt or a SIGTERM ends a run as an error does: the temporary directory, which
// holds the fetched compiler, is removed before the process exits (ADR-063 decision 37,
// note of 2026-11-30, by which the generator deletes it).
func TestASignalLeavesNoTemporaryDirectory(t *testing.T) {
	expectfail.Run(t, "a signal ends adaptergen before its deferred calls run (ADR-063 decision 37)", func(t testing.TB) {
		for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
			fetching := make(chan struct{}, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				fetching <- struct{}{}
				<-r.Context().Done()
			}))
			tmp := t.TempDir()
			cmd := exec.Command(os.Args[0], "-test.run=^$")
			cmd.Env = append(os.Environ(), "TMPDIR="+tmp, "AIOPS_ADAPTERGEN_URL="+srv.URL+"/protoc.zip", "AIOPS_ADAPTERGEN_ROOT="+t.TempDir())
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-fetching:
			case <-time.After(10 * time.Second):
				cmd.Process.Kill()
			}
			cmd.Process.Signal(sig)
			err := cmd.Wait()
			srv.Close()
			left, _ := os.ReadDir(tmp)
			if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); !ok || ws.Signaled() || len(left) > 0 {
				t.Errorf("adaptergen after %v during the fetch: %v, %d entries left in the temporary directory; want an exit with nothing left", sig, err, len(left))
			}
		}
	})
}
