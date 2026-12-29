// SPDX-License-Identifier: Apache-2.0

package testdist

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/aiopsctl"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

func TestSetDoesNotDecideTheSwitch(t *testing.T) {
	const profile, row = "set-test", "extra"
	home := t.TempDir()
	layer := filepath.Join(home, "profiles", profile, "aiops.patch.yml")
	patch := filepath.Join(t.TempDir(), "git.yml")
	put := func(file, text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(file string) string {
		t.Helper()
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if err := os.MkdirAll(filepath.Dir(layer), 0o700); err != nil {
		t.Fatal(err)
	}
	put(filepath.Join(filepath.Dir(layer), "profile.yaml"), "bundles: [smoke]\n")
	put(layer, "- {id: extra, enabled: false, config: {note: profile, tag: kept}}\n")
	put(patch, "- {id: extra, set: {note: git}}\n")
	ops := cliOperations(t, home)
	ctx := t.Context()
	caller := operations.Caller{Patches: []string{patch}}
	check := func(c operations.Caller, on bool, enabled, config operations.SiteLayer, want map[string]any) {
		t.Helper()
		s, err := ops.Site(ctx, operations.SiteRequest{Caller: c, Home: home, Profile: profile})
		if err != nil || len(s.Added) != 1 || s.Added[0].ID != "smoke" || !s.Added[0].Bundle {
			t.Fatalf("Site = %+v, %v; want the optional smoke bundle", s, err)
		}
		rows := s.Added[0].Rows
		i := slices.IndexFunc(rows, func(r operations.AddedRow) bool { return r.ID == row })
		if i < 0 {
			t.Fatalf("Site does not list %s of smoke", row)
		}
		if r := rows[i]; r.Enabled != on || r.EnabledBy != enabled || r.ConfigBy != config || r.Denied != "" ||
			!slices.Equal(r.Settings, slices.Sorted(maps.Keys(want))) {
			t.Errorf("Site row = %+v; want enabled %t by %+v, config by %+v and settings %v", r, on, enabled, config, slices.Sorted(maps.Keys(want)))
		}
		q := launch.RenderRequest{Home: home, Profile: profile, Server: true, Patches: c.Patches}
		r, err := ops.Render(ctx, operations.RenderRequest{RenderRequest: q})
		if err != nil {
			t.Fatal(err)
		}
		i = slices.IndexFunc(r.Composition.Rows, func(r launch.Row) bool { return r.ID == row })
		if i < 0 {
			t.Fatalf("render does not list %s", row)
		}
		if got, _ := r.Composition.Rows[i].Config.(map[string]any); !maps.Equal(got, want) {
			t.Errorf("rendered config = %v, want %v", got, want)
		}
	}
	profileLayer := operations.SiteLayer{Layer: operations.LayerProfile}
	bundleLayer := operations.SiteLayer{Layer: operations.LayerBundle}
	patchLayer := operations.SiteLayer{Layer: operations.LayerPatch, File: patch}
	merged := map[string]any{"note": "git", "tag": "kept"}
	check(caller, false, profileLayer, patchLayer, merged)
	q := operations.RowRequest{Caller: caller, Home: home, Profile: profile, Row: row}
	if ch, err := ops.Enable(ctx, q); err != nil || !slices.Equal(ch.Written, []string{layer}) {
		t.Fatalf("enable under set alone = %+v, %v; want the profile switch written", ch, err)
	}
	check(caller, true, profileLayer, patchLayer, merged)
	check(operations.Caller{}, true, profileLayer, profileLayer, map[string]any{"note": "profile", "tag": "kept"})
	if ch, err := ops.Disable(ctx, q); err != nil || !slices.Equal(ch.Written, []string{layer}) {
		t.Fatalf("disable under set alone = %+v, %v; want the profile switch dropped", ch, err)
	}
	check(caller, false, bundleLayer, patchLayer, merged)
	check(operations.Caller{}, false, bundleLayer, profileLayer, map[string]any{"note": "profile", "tag": "kept"})

	const opposed = "- {id: extra, enabled: false, set: {note: git}}\n"
	put(patch, opposed)
	check(caller, false, patchLayer, patchLayer, merged)
	// The lock records every attempt, including a refusal.
	files := func() map[string]string {
		t.Helper()
		out := map[string]string{}
		if err := filepath.WalkDir(home, func(file string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || file == filepath.Join(home, "write.lock") {
				return err
			}
			b, err := os.ReadFile(file)
			out[file] = string(b)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := files()
	ch, err := ops.Enable(ctx, q)
	if cause := pluginmanager.Failure(err); !errors.Is(err, operations.ErrLayer) || !cause.Has(wire.CauseGit) ||
		!strings.Contains(cause.Text, "extra has enabled: false in "+patch+", a --patch file of the process") {
		t.Errorf("enable under an opposing patch = %v; want cause git naming the row, value and file", err)
	}
	if len(ch.Written) != 0 || !maps.Equal(files(), before) || read(patch) != opposed {
		t.Error("the refused switch changed the home or the patch")
	}

	put(layer, "- {id: extra, set: {tag: profile-set}}\n")
	check(operations.Caller{}, false, bundleLayer, profileLayer, map[string]any{"note": "extra", "tag": "profile-set"})
}

type siteCommand func(context.Context, commands.Invocation) error

func (f siteCommand) Run(ctx context.Context, inv commands.Invocation) error { return f(ctx, inv) }

// cliOperations keeps a command open so the test can use the same operations row as aiopsctl.
func cliOperations(t *testing.T, home string) operations.Operations {
	t.Helper()
	d, err := Distribution()
	if err != nil {
		t.Fatal(err)
	}
	trusted.Write(t, home, d.Signed)
	service, release := make(chan operations.Operations, 1), make(chan struct{})
	const id = "aiops/command-plugin"
	e := d.Registry.Modules[id]
	e.Plugin.Apply = func(c *kernel.Context, _ any) error {
		ops := operations.Key.Of(c)
		return commands.Key.Of(c).Register(c, commands.Spec{Path: []string{"inspect-site"}}, siteCommand(func(ctx context.Context, _ commands.Invocation) error {
			service <- ops
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}))
	}
	d.Registry.Modules[id] = e
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), time.Minute)
	var stderr bytes.Buffer
	var code int
	done := make(chan struct{})
	go func() {
		defer close(done)
		code = aiopsctl.Run(ctx, []string{"inspect-site"}, aiopsctl.Process{Out: io.Discard, Err: &stderr,
			Environ: []string{"AIOPS_HOME=" + home}, Dir: home, Files: os.DirFS("/")},
			aiopsctl.Distribution{Registry: d.Registry, Signed: d.Signed, Shipped: d.Shipped, Limits: boot.DefaultLimits()})
	}()
	t.Cleanup(func() {
		defer cancel()
		close(release)
		<-done
		if code != 0 {
			t.Errorf("inspect-site exited %d:\n%s", code, stderr.String())
		}
	})
	select {
	case ops := <-service:
		return ops
	case <-done:
		t.Fatalf("inspect-site exited %d without operations:\n%s", code, stderr.String())
	case <-ctx.Done():
		t.Fatal("inspect-site did not reach operations:", ctx.Err())
	}
	return nil
}
