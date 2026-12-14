// SPDX-License-Identifier: Apache-2.0

package recomposition

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

// The operator gets the reason in the failed generation itself, not just
// in a log on the server (ADR-061 decisions 52 and 61). The fixture owns
// the process and its endpoint. Pause it before the first enable, then
// resume it and make another attempt on the same home.
func TestRemoteVerdictNamesTheUnansweredInstance(t *testing.T) {
	patch := filepath.Join(t.TempDir(), "providers.yml")
	providers, _, _ := strings.Cut(remoteRows, "- {id: echo:e1,")
	if err := os.WriteFile(patch, []byte(providers), 0o644); err != nil {
		t.Fatal(err)
	}
	var instance *harness.Instance
	var paused bool
	w := bootInstalled(t, harness.Options{Install: func(home string) error {
		bundle := []byte("- insert:\n    - {id: e1, plugin: aiops-test/echo, roles: [api], enabled: false, config: {note: a, tag: t}}\n")
		var err error
		instance, err = harness.Remote(t, home, "smoke", "echo", bundle, `{"echoers":{"version":"0.2","suite":5}}`)
		if err != nil {
			return err
		}
		if err := instance.Stop(); err != nil {
			return err
		}
		paused = true
		t.Cleanup(func() {
			if paused {
				_ = instance.Continue()
			}
		})
		profile := filepath.Join(home, "profiles", "smoke")
		if err := os.MkdirAll(profile, 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(profile, "profile.yaml"), []byte("bundles: [smoke, aiops-test/echo]\n"), 0o644)
	}}, patch)
	const enable = liveBase + "- {id: echo:e1, enabled: true}\n"
	s := w.verdictOf(w.submitBody(enable, ""))
	v, ok := verdict(s.State.Reload, "echo:e1")
	if !ok || s.State.Reload.Status != "rolled back" || v.Outcome != "fail" || v.State != "PENDING" || !strings.Contains(s.Output, "reported to sidecars") {
		t.Fatalf("expected a rolled-back unanswered dial: %+v", s.State.Reload)
	}
	const reason = `the instance of aiops-test/echo did not answer: run "aiopsctl plugin start aiops-test/echo"`
	expectfail.Run(t, "reload: the final verdict omits the proxy's reason", func(t testing.TB) {
		if v.Detail != reason {
			t.Errorf("the final verdict of %s is %q; want the server's reason %q", v.ID, v.Detail, reason)
		}
	})
	if err := instance.Continue(); err != nil {
		t.Fatal(err)
	}
	paused = false
	// An enable renews the attempt in the endpoint table. The next
	// generation must not inherit the refusal of the old mount.
	file := filepath.Join(w.p.Home, "sidecars.json")
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	next := strings.Replace(string(b), fmt.Sprintf("%032x", 1), fmt.Sprintf("%032x", 2), 1)
	if next == string(b) {
		t.Fatal("the fixture did not write its first attempt")
	}
	if err := os.WriteFile(file+".new", []byte(next), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(file+".new", file); err != nil {
		t.Fatal(err)
	}
	s = w.verdictOf(w.submitBody(enable, ""))
	v, ok = verdict(s.State.Reload, "echo:e1")
	if !ok || s.State.Reload.Status != "passed" || v.Outcome != "pass" || v.State != "ACTIVE" || v.Detail != "" {
		t.Errorf("after the instance answered: %+v", s.State.Reload)
	}
	w.stop()
}
