// SPDX-License-Identifier: Apache-2.0

package agentrun

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	harnessremote "github.com/mutex-solutions/aiops-platform/examples/harness-remote"
	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	harnessnative "github.com/mutex-solutions/aiops-platform/plugins/harness-native"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/test/agentrun/agentsite"
	"github.com/mutex-solutions/aiops-platform/test/internal/proc"
	"github.com/mutex-solutions/aiops-platform/test/remotewire/proxytest"
)

// remoteHarness builds the main of example/harness-remote and starts it as the instance of the home h, in
// the mutual TLS form, and returns its address.
func remoteHarness(t *testing.T, h *proxytest.Home) string {
	t.Helper()
	h.Pair(harnessremote.ID)
	bin, creds, addr := filepath.Join(t.TempDir(), "harness-remote"), filepath.Join(h.Dir, "remote", "instances", filepath.FromSlash(harnessremote.ID)), proc.Address(t)
	build := exec.CommandContext(t.Context(), "go", slices.Concat([]string{"build"}, plugingen.BuildFlags, []string{"-o", bin, "./examples/harness-remote/cmd/harness-remote"})...)
	build.Dir = agentsite.Repo()
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build of the harness: %v\n%s", err, out)
	}
	cert, err := os.ReadFile(filepath.Join(creds, "cert.pem"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := proc.Command(context.Background(), bin)
	cmd.Env = append(os.Environ(), "AIOPS_REMOTE_LISTEN="+addr, "AIOPS_REMOTE_CREDENTIALS="+creds)
	child, err := proc.Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-child.Done():
			if err := child.Err(); err != nil {
				t.Errorf("the process of the harness ends with %v", err)
			}
		case <-time.After(20 * time.Second):
			child.Kill()
			t.Error("the process of the harness does not end")
		}
	})
	if !child.Listening(addr, cert, 20*time.Second) {
		t.Fatal("the process of the harness does not listen")
	}
	return addr
}

// TestTheSuiteOnThreeHarnesses: what a harness owes holds for the fake, for harness-native and for
// example/harness-remote, whose process the proxy of the release reaches over mutual TLS. Each case of the
// suite has a mount of its own.
func TestTheSuiteOnThreeHarnesses(t *testing.T) {
	inProcess := func(p kernel.Plugin) conformance.Mount {
		return func(t *testing.T) (conformance.Subject, *kernel.Root) {
			root := kerneltest.New(t)
			return conformance.Contribution(root.Plugin(p, nil)), root
		}
	}
	t.Run("the fake", func(t *testing.T) {
		conformance.Run(t, inProcess(kernel.Define(kernel.Plugin{ID: "aiops/loop-fake", Inject: []kernel.Dep{kernel.Need(harnesses.Key)},
			Apply: func(c *kernel.Context, _ any) error { return harnesses.Key.Of(c).Register(c, "loop", fake.NewLoop()) }})))
	})
	t.Run("harness-native", func(t *testing.T) { conformance.Run(t, inProcess(harnessnative.Plugin)) })
	t.Run("harness-remote", func(t *testing.T) {
		h := proxytest.NewHome(t)
		h.Line(harnessremote.ID, remoteHarness(t, h), proxytest.Attempt(1))
		conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
			_, mint := tenantsfake.NewFor(kernel.Plugin{Provides: []kernel.AnyKey{tenants.Key, tenants.AuthzKey, tenants.RootsKey}})
			k := h.KernelWith(t, mint)
			return conformance.Contribution(k.Root.Plugin(proxytest.Suite(t, harnessremote.Manifest), map[string]any{"name": "remote"}), tenants.MintKey), k.Root
		})
	})
}
