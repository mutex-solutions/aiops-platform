// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The fake passes the suite that the operations row passes (ADR-061 decision 18).
func TestConformance(t *testing.T) { conformance.Run(t, mount) }

// pendingFails marks the cases of operations 0.6 that the fake does not pass yet, each
// with why (ADR-063 decision 29). It is empty: the Python template of echoers landed with
// the template and the example of T4, and the case of it joins Run.
var pendingFails = expectfail.Set{}

// fakeFails marks the cases of the suite that the fake does not pass yet, each with
// why (ADR-063 decision 29): §4 (bx) O8.
var fakeFails = expectfail.Set{
	"operations.O50 trust add refuses a relative key file":                            "the fake reads a relative key file and refuses it by its contents, not as usage",
	"operations.O51 trust add refuses a public key with trailing text or PEM headers": "the fake accepts a public key with trailing text or PEM headers",
	"operations.O52 each request path refuses a relative path as the row does":        "the fake lacks the row's absolute-path checks of several request paths",
}

// TestPendingConformance runs the cases of operations 0.6 apart from Run, until each
// passes and joins Run.
func TestPendingConformance(t *testing.T) {
	conformance.RunPending(t, func(t *testing.T, s conformance.Setup) conformance.Subject {
		pendingFails.Case(t)
		return mount(t, s)
	})
}

// mount mounts the fake on a root of its own with the config that s gives it.
func mount(t *testing.T, s conformance.Setup) conformance.Subject {
	fakeFails.Case(t)
	const registry = "registry.fake"
	images := map[string][]byte{}
	for name, manifest := range s.Images {
		images[registry+"/"+name+":dist"] = manifest
	}
	remote := map[string]fake.Remote{}
	for id, r := range s.Remote {
		remote[id] = fake.Remote(r)
	}
	f, p := fake.NewWith(fake.Config{LockWait: s.LockWait, Held: s.Held, Interrupted: s.Interrupted, Shipped: s.Shipped, Rendered: s.Rendered,
		Images: images, Artifact: s.Artifact,
		Template: s.Template, PyTemplate: s.PyTemplate, Summary: s.Plugin.Summary, Failed: s.Plugin.Failed, Skipped: s.Plugin.Skipped,
		Verdict: s.Verdict, Result: s.Result, Socket: s.Socket, Built: s.Built, Running: s.Result != nil || s.Socket != "", Remote: remote})
	root := kerneltest.New(t)
	fb := root.Plugin(p, nil)
	deftest.Active(t, fb)
	return conformance.Subject{Root: root, Provider: fb, Home: filepath.Join(t.TempDir(), "home"), Dir: t.TempDir(), Registry: registry,
		Runtime: func(r conformance.Runtime) {
			f.SetRuntime(fake.Runtime{None: r.None, Kernel: r.Kernel, Running: r.Running, Systemd: r.Systemd, StopFails: r.StopFails, RestartFails: r.RestartFails})
		}, Units: f.Units}
}

// The fake refuses a remove from a profile whose Rendered holds an error, as the row
// keeps a change only when the changed profile renders, and writes nothing. Its
// install, which renders nothing, puts the artifact there first, which the row does
// not, so the suite has no such case.
func TestRemoveFromAProfileThatDoesNotCompose(t *testing.T) {
	dev := launch.Rendered{Diagnostics: []launch.Diagnostic{{Check: "compose", Text: "acme/gone is no plugin"}}}
	_, p := fake.NewWith(fake.Config{Shipped: conformance.Shipped, Rendered: map[string]launch.Rendered{"dev": dev}, Artifact: conformance.Artifact})
	root := kerneltest.New(t)
	deftest.Active(t, root.Plugin(p, nil))
	_, _, ops := deftest.Consume(t, root, operations.Key)
	ctx, dir, home := t.Context(), t.TempDir(), filepath.Join(t.TempDir(), "home")
	c := operations.Caller{Env: func(n string) (string, bool) { return "pw", n == operations.KeyPasswordVar }}
	key, out := filepath.Join(dir, "author"), filepath.Join(dir, "out")
	if err := os.WriteFile(filepath.Join(dir, "bundle.yaml"), []byte("[]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := ops.GenerateKey(ctx, operations.KeyRequest{Caller: c, Prefix: key})
	if err == nil {
		_, err = ops.AddTrust(ctx, operations.TrustRequest{Caller: c, Home: home, KeyFile: key + ".pub", IDs: []string{"acme/*"}})
	}
	if err == nil {
		_, err = ops.Pack(ctx, operations.PackRequest{Caller: c, Dir: dir, Out: out})
	}
	if err == nil {
		_, err = ops.Sign(ctx, operations.SignRequest{Caller: c, Out: out, Key: key + ".key"})
	}
	if err == nil {
		_, err = ops.Install(ctx, operations.InstallRequest{Caller: c, Home: home, Profile: "dev", Spec: out})
	}
	if err != nil {
		t.Fatal(err)
	}
	before, _ := ops.Home(ctx, operations.HomeRequest{Home: home, Profile: "dev"})
	_, err = ops.Remove(ctx, operations.RemoveRequest{Caller: c, Home: home, Profile: "dev", ID: conformance.Artifact.ID})
	if after, _ := ops.Home(ctx, operations.HomeRequest{Home: home, Profile: "dev"}); !errors.Is(err, operations.ErrRefused) || !reflect.DeepEqual(after, before) {
		t.Errorf("Remove from a profile that does not compose: %v; want ErrRefused and nothing written", err)
	}
}

// The fake reports nothing from Inventory, since the definition takes no
// registration (ADR-060 decision 12).
func TestInventoryIsEmpty(t *testing.T) {
	f, _ := fake.New()
	if got := f.Inventory(); len(got) != 0 {
		t.Fatalf("Inventory = %v", got)
	}
}
