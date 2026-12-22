// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	configrefs "github.com/mutex-solutions/aiops-platform/plugins/config-refs"
	keklocalfile "github.com/mutex-solutions/aiops-platform/plugins/kek-local-file"
	refsdef "github.com/mutex-solutions/aiops-platform/sdk/def/configrefs/v0"
	kek "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The key comes through the row of config-refs as it does on a site, byte for byte, and a
// file that is not there fails the row with its name.
func TestAMissingKeyFileNamesTheFile(t *testing.T) {
	// No text: it holds a zero, no valid UTF-8, and a line feed at its end.
	key := strings.Repeat("\x00\xff\xfe\x81", 7) + "\x80\r\n\n"
	dir := t.TempDir()
	launcher, lp := launchfake.New()
	launcher.Flags = map[string]string{"refs-dir": dir}
	drained := launcher.Registration()
	root := kerneltest.New(t)
	kerneltest.Mount(root, lp)
	if err := root.Plugin(configrefs.Plugin, map[string]any{"maxFileBytes": int64(64)}).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]any{"key": launch.Ref{Scheme: "file", Name: "kek-key"}}
	f := root.Plugin(keklocalfile.Plugin, cfg)
	if err := f.Await(t.Context()); !errors.Is(err, refsdef.ErrUnresolved) || !strings.Contains(err.Error(), "${file:kek-key}") {
		t.Errorf("with no key file the row ended with %v; want a refusal that names ${file:kek-key}", err)
	}
	if st, err := f.State(t.Context()); err != nil || st != kernel.Failed {
		t.Errorf("with no key file the row is %s, %v; want FAILED", st, err)
	}
	if _, err := drained.Drained(t.Context()); err == nil {
		t.Error("a row that did not load registered Drained()")
	}
	if err := errors.Join(f.Dispose(t.Context()), os.WriteFile(filepath.Join(dir, "kek-key"), []byte(key), 0o600)); err != nil {
		t.Fatal(err)
	}
	if err := root.Plugin(keklocalfile.Plugin, cfg).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	// A row that is given the same bytes opens what the first one wrapped.
	other := kerneltest.New(t)
	_, op := launchfake.New()
	kerneltest.Mount(other, op)
	if err := other.Plugin(keklocalfile.Plugin, map[string]any{"key": key}).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx := tenantsfake.As(t.Context(), "acme")
	wrapped, err := kekOf(root).Wrap(ctx, []byte("dek"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := kekOf(other).Unwrap(ctx, wrapped); err != nil || string(got) != "dek" {
		t.Errorf("the key that the row read is not that of the file: %v", err)
	}
}

func kekOf(root *kernel.Root) (v kek.KEK) {
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "aiops-test/user", Inject: []kernel.Dep{kernel.Need(kek.Key)},
		Apply: func(c *kernel.Context, _ any) error { v = kek.Key.Of(c); return nil }}))
	return v
}
