// SPDX-License-Identifier: Apache-2.0

package operations_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/operations"
	ops "github.com/mutex-solutions/aiops-platform/plugins/operations/internal/operations"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
)

// The writer of a remote row that no install made, which test/trusted calls, writes
// through the code of install: for an artifact of remote code under a non-reserved id,
// the kept files, the record, the lock entry and the entry of trust.yaml that it writes
// are, byte for byte, those that install of the same artifact writes beside a key that
// trust add lists for the id and the runtime remote (ADR-020 decisions 32 and 38;
// G3-D20).
func TestRemoteRowWritesWhatInstallWrites(t *testing.T) {
	expectfail.Run(t, "lane A3: the writer of a remote row is not built", func(t testing.TB) {
		b := box{Tools: &launchfake.Tools{}, s: conformance.Setup{Shipped: conformance.Shipped, Plugin: conformance.Plugin{Summary: conformance.EchoRemote}}}
		lib := ops.Library{LockWait: time.Minute, Box: b}
		c := def.Caller{Env: func(n string) (string, bool) { return "the cases' password", n == def.KeyPasswordVar }}
		keys := t.TempDir()
		if _, err := lib.GenerateKey(t.Context(), def.KeyRequest{Caller: c, Prefix: filepath.Join(keys, "signer")}); err != nil {
			t.Fatal(err)
		}
		dir, out := filepath.Join(t.TempDir(), "echo-remote"), filepath.Join(t.TempDir(), "artifact")
		for f, data := range conformance.RemotePlugin {
			if err := errors.Join(os.MkdirAll(dir, 0o755), os.WriteFile(filepath.Join(dir, f), data, 0o644)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := lib.Pack(t.Context(), def.PackRequest{Caller: c, Dir: dir, Out: out}); err != nil {
			t.Fatal(err)
		}
		if _, err := lib.Sign(t.Context(), def.SignRequest{Caller: c, Out: out, Key: filepath.Join(keys, "signer.key")}); err != nil {
			t.Fatal(err)
		}
		reg := ocitest.New(t, ocitest.Options{})
		pushed, err := lib.Push(t.Context(), def.PushRequest{Caller: c, Out: out, Registry: reg.Host + "/echo-remote"})
		if err != nil {
			t.Fatal(err)
		}
		id, pub := conformance.EchoRemote.ID, filepath.Join(keys, "signer.pub")
		installed, written := filepath.Join(t.TempDir(), "home"), filepath.Join(t.TempDir(), "home")
		if _, err := lib.AddTrust(t.Context(), def.TrustRequest{Caller: c, Home: installed, KeyFile: pub, IDs: []string{id}, Runtimes: []string{"remote"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := lib.Install(t.Context(), def.InstallRequest{Caller: c, Home: installed, Profile: "dev", Spec: pushed.Spec}); err != nil {
			t.Fatal(err)
		}
		if err := operations.RemoteRow(t.Context(), written, "dev", out, pub, false); err != nil {
			t.Fatal(err)
		}
		files := 0
		err = filepath.WalkDir(written, func(p string, e fs.DirEntry, err error) error {
			rel, _ := filepath.Rel(written, p)
			if err != nil || e.IsDir() || rel == "write.lock" {
				return err
			}
			files++
			got, err := os.ReadFile(p)
			want, werr := os.ReadFile(filepath.Join(installed, rel))
			if err = errors.Join(err, werr); err == nil && !bytes.Equal(got, want) {
				t.Errorf("%s differs from what install writes:\n%s\nwant\n%s", rel, got, want)
			}
			return err
		})
		// trust.yaml, the lock entry, the three kept files and the four files of the record
		if err != nil || files != 9 {
			t.Errorf("the writer wrote %d files, %v; want the 9 files of the row that install writes", files, err)
		}
	})
}
