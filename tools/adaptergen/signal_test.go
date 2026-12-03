package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// TestMain runs main in a process of the test binary when
// TestASignalLeavesNoTemporaryDirectory starts one, with the compiler fetched from the
// URL it gives, and checked against the SHA-256 sums it gives, where it gives them.
func TestMain(m *testing.M) {
	if url := os.Getenv("AIOPS_ADAPTERGEN_URL"); url != "" {
		compiler.url = url
		if sums := os.Getenv("AIOPS_ADAPTERGEN_SUMS"); sums != "" {
			compiler.archive, compiler.binary, _ = strings.Cut(sums, " ")
		}
		os.Args = []string{"adaptergen", os.Getenv("AIOPS_ADAPTERGEN_ROOT")}
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// signalMarks are the cases of TestASignalLeavesNoTemporaryDirectory that fail until the
// build of protoc-gen-go keeps its work directory in the generator's own.
var signalMarks = expectfail.Set{
	"interrupt during the build":  "the go command that builds protoc-gen-go keeps its work directory in $TMPDIR, which its kill leaves there",
	"terminated during the build": "the go command that builds protoc-gen-go keeps its work directory in $TMPDIR, which its kill leaves there",
}

// An interrupt or a SIGTERM ends a run as an error does: the temporary directory, which
// holds the fetched compiler, is removed before the process exits (ADR-063 decision 37,
// note of 2026-11-30, by which the generator deletes it), during the fetch and during the
// build of protoc-gen-go, whose go command the signal kills, so that the work directory of
// that command, which holds the linked binary, is in the generator's own directory too.
func TestASignalLeavesNoTemporaryDirectory(t *testing.T) {
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(sig.String()+" during the fetch", func(t *testing.T) {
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
		})
		name := map[os.Signal]string{os.Interrupt: "interrupt", syscall.SIGTERM: "terminated"}[sig] + " during the build"
		t.Run(name, func(t *testing.T) {
			signalMarks.Run(t, name, func(t testing.TB) {
				script := "#!/bin/sh\nexit 1\n"
				zipped := archive(t, map[string]string{"bin/protoc": script})
				srv, _ := serve(t, zipped)
				tmp := t.TempDir()
				cmd := exec.Command(os.Args[0], "-test.run=^$")
				cmd.Env = append(os.Environ(), "TMPDIR="+tmp, "GOPROXY=off", "AIOPS_ADAPTERGEN_URL="+srv.URL+"/protoc.zip",
					"AIOPS_ADAPTERGEN_SUMS="+sha(zipped)+" "+sha([]byte(script)), "AIOPS_ADAPTERGEN_ROOT="+pluginRoot(t, map[string]string{}))
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				// The go command makes its work directory, go-build*, as it starts to build.
				building := false
				for deadline := time.Now().Add(60 * time.Second); !building && time.Now().Before(deadline); time.Sleep(time.Millisecond) {
					a, _ := filepath.Glob(filepath.Join(tmp, "go-build*"))
					b, _ := filepath.Glob(filepath.Join(tmp, "adaptergen-*", "go-build*"))
					building = len(a)+len(b) > 0
				}
				if !building {
					cmd.Process.Kill()
					t.Fatalf("no build of protoc-gen-go was seen in 60 s: %v", cmd.Wait())
				}
				cmd.Process.Signal(sig)
				err := cmd.Wait()
				left, _ := os.ReadDir(tmp)
				var names []string
				for _, e := range left {
					names = append(names, e.Name())
				}
				if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); !ok || ws.Signaled() || len(left) > 0 {
					t.Errorf("adaptergen after %v during the build: %v, %q left in the temporary directory; want an exit with nothing left", sig, err, names)
				}
			})
		})
	}
}
