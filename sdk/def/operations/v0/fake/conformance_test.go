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

// remoteFails marks the cases of remote code that fail on the fake (ADR-063 decision 29).
var remoteFails = expectfail.Set{
	"operations.O28 Home reads what the home holds of each remote plugin and the fingerprint of the kernel":                                                           "D3's next commit: the fake holds no remote code",
	"operations.O29 plugin start refuses an id with no unit, a unit that install does not render, no runtime and no home, and writes and starts nothing":              "D3's next commit: Start of the fake is a stand-in that answers not built",
	"operations.O30 plugin start runs the unit and attaches the kernel container once, and a second start starts nothing":                                             "D3's next commit: Start of the fake is a stand-in that answers not built",
	"operations.O31 plugin start writes a pin and an endpoint that the home lacks under the lock, and restarts an instance that ran":                                  "D3's next commit: Start of the fake is a stand-in that answers not built",
	"operations.O32 plugin enable of a remote row whose endpoint or pin the home lacks is refused, and writes and submits nothing":                                    "D3's next commit: the fake holds no remote code",
	"operations.O33 plugin disable of the last enabled row of a remote plugin deletes its pin, submits, and then stops its unit":                                      "D3's next commit: the fake holds no remote code",
	"operations.O34 plugin remove of a remote plugin stops its unit before it deletes its files, and leaves a unit that another profile enables":                      "D3's next commit: the fake holds no remote code",
	"operations.O35 plugin renew-kernel makes a new kernel pair, restarts each unit that runs and changes no pin":                                                     "D3's next commit: RenewKernel of the fake is a stand-in that answers not built",
	"operations.O36 plugin new refuses a remote form of a registry with no remote contribution, a runtime outside its flag and Python in process, and writes nothing": "D3's next commit: New of the fake reads no runtime",
	"operations.O37 plugin check of remote code with no container runtime reports step 7 not run and names it, with no attestation, and a check 9 denial fails it":    "D3's next commit: Check of the fake runs step 7 of remote code",
	"operations.O38 plugin verify of remote code with no container runtime runs neither the step image nor suites, and does not pass":                                 "D3's next commit: Verify of the fake runs no step image",
	"operations.O39 plugin inspect of remote code answers the image reference by digest":                                                                              "D3's next commit: the fake packs no image",
	"operations.O40 plugin smoke of remote code with no repository, or one with a tag, is a usage error that calls no part of the toolbox":                            "D3's next commit: Smoke of the fake reads no repository",
}

// The fake passes the cases of remote code of 0.5, which the row joins case by case.
func TestRemoteConformance(t *testing.T) {
	conformance.RunRemote(t, func(t *testing.T, s conformance.Setup) conformance.Subject {
		remoteFails.Case(t)
		return mount(t, s)
	})
}

// mount mounts the fake on a root of its own with the config that s gives it.
func mount(t *testing.T, s conformance.Setup) conformance.Subject {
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
		Template: s.Template, Summary: s.Plugin.Summary, Failed: s.Plugin.Failed, Skipped: s.Plugin.Skipped,
		Verdict: s.Verdict, Result: s.Result, Socket: s.Socket, Built: s.Built, Running: s.Result != nil || s.Socket != "", Remote: remote})
	root := kerneltest.New(t)
	fb := root.Plugin(p, nil)
	deftest.Active(t, fb)
	return conformance.Subject{Root: root, Provider: fb, Home: filepath.Join(t.TempDir(), "home"), Dir: t.TempDir(), Registry: registry,
		Runtime: func(r conformance.Runtime) { f.SetRuntime(fake.Runtime(r)) }, Units: f.Units}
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
