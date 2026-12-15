// SPDX-License-Identifier: Apache-2.0

package reloadsocket

import (
	"fmt"
	"os"
	"runtime"
	"testing"
)

// TestMain creates testdata/run, the dir of testdata/cycle.yaml, with mode 0700
// before the tests and removes it after them, since Git records no directory mode
// (ADR-062 decision 18). It creates that directory under a temporary working
// directory of its own process, not in the tree, so two test binaries never share
// it (§4 (ar) 17). The row serves on Linux only, so elsewhere no test runs.
func TestMain(m *testing.M) {
	if runtime.GOOS != "linux" {
		fmt.Println("reload-socket serves on Linux only; no test runs on", runtime.GOOS)
		os.Exit(0)
	}
	if os.Getenv("AIOPS_PEER_SOCKET") != "" { // the client of the peer test, as another user
		os.Exit(m.Run())
	}
	os.Exit(runTests(m))
}

// Run from a private directory so two test binaries never share the
// relative path in the generated cycle config. No writes reach the checkout.
func runTests(m *testing.M) (code int) {
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Println(err)
		return 1
	}
	dir, err := os.MkdirTemp("", "reload-cycle-")
	if err != nil {
		fmt.Println(err)
		return 1
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			fmt.Println(err)
			code = 1
		}
	}()
	if err := os.Chdir(dir); err != nil {
		fmt.Println(err)
		return 1
	}
	defer func() {
		if err := os.Chdir(cwd); err != nil {
			fmt.Println(err)
			code = 1
		}
	}()
	if err := os.MkdirAll("testdata/run", 0o700); err != nil {
		fmt.Println(err)
		return 1
	}
	return m.Run()
}
