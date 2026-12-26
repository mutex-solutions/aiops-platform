// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/index"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reloadfake "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/managertest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
)

// beside is a process that runs dev on home with a plugin manager on the library l, which has no
// dialer and no environment. seen is called for each request before the library.
func beside(t *testing.T, l Library, home string, seen func(route string, b wire.Request)) *managertest.Process {
	t.Helper()
	q, _ := reloadfake.New()
	dialled := false
	t.Cleanup(func() {
		if dialled {
			t.Error("the plugin manager dialled")
		}
	})
	c := def.Caller{Reload: q, Dial: failDial(&dialled)}
	return managertest.Serve(t, home, func(w http.ResponseWriter, r *http.Request) {
		var b wire.Request
		_ = json.NewDecoder(r.Body).Decode(&b)
		route := strings.TrimPrefix(r.URL.Path, pluginmanager.Root+"/")
		if seen != nil {
			seen(route, b)
		}
		var ch def.Change
		var err error
		switch route {
		case "install":
			ch, err = l.Install(t.Context(), def.InstallRequest{Caller: c, Home: home, Profile: "dev", Spec: b.Spec, Index: b.Index, Incoming: b.Digest})
		case "disable":
			ch, err = l.Disable(t.Context(), def.RowRequest{Caller: c, Home: home, Profile: "dev", Row: b.Row})
		case "remove":
			ch, err = l.Remove(t.Context(), def.RemoveRequest{Caller: c, Home: home, Profile: "dev", ID: b.ID})
		}
		managertest.Says(pluginmanager.Changes(ch, err))(w, r)
	})
}

// incomingOf is what incoming/ of the home holds, but its lock.
func incomingOf(t *testing.T, home string) (out []string) {
	t.Helper()
	es, err := os.ReadDir(filepath.Join(home, "incoming"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		if e.Name() != ".lock" {
			out = append(out, e.Name())
		}
	}
	return out
}

// aiopsctl pulls the artifact, with the credentials of who runs it, and the manager installs what it
// finds under incoming/ of the home, by its digest and with no dial. The directory is gone when the
// command ends, and so is what an earlier command left; one that another command uses stays (ADR-067
// decision 4).
func TestInstallBesideAProcess(t *testing.T) {
	t.Parallel()
	l := Library{Box: installBox{&packBox{sum: packSummary()}}, LockWait: lockPoll}
	home := filepath.Join(t.TempDir(), "home")
	out, reg := signedPack(t, l, home, pack, "acme"), ocitest.New(t, ocitest.Options{})
	pushed, err := l.Push(t.Context(), def.PushRequest{Caller: caller(), Out: out, Registry: reg.Host + "/x"})
	if err != nil {
		t.Fatal(err)
	}
	repo, digest, _ := strings.Cut(pushed.Spec, "@")
	left := strings.Replace(digest, ":", "-", 1)
	for _, old := range []string{"sha256-old", "sha256-used"} {
		if err := os.MkdirAll(filepath.Join(home, "incoming", old), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	used, err := flocked(filepath.Join(home, "incoming", "sha256-used"), os.O_RDONLY, 1) // LOCK_SH
	if err != nil {
		t.Fatal(err)
	}
	defer used.Close()
	var bodies []wire.Request
	beside(t, l, home, func(_ string, b wire.Request) {
		if got := incomingOf(t, home); len(bodies) == 0 && !slices.Equal(got, []string{left, "sha256-used"}) && !slices.Equal(got, []string{"sha256-used", left}) {
			t.Errorf("during the request incoming/ holds %q", got)
		}
		bodies = append(bodies, b)
	})
	install := func(spec string) (def.Change, error) {
		return l.Install(t.Context(), def.InstallRequest{Caller: caller(), Home: home, Profile: "dev", Spec: spec})
	}
	ch, err := install(repo + ":0.1.0")
	if err != nil || ch.Artifact.Digest != digest || ch.Result == nil {
		t.Fatalf("Install = %+v, %v; want %s", ch, err, digest)
	}
	if len(bodies) != 1 || bodies[0].Digest != digest || bodies[0].Spec != pushed.Spec || bodies[0].Index != "" {
		t.Errorf("the process was asked for %+v; want the digest %s of %s", bodies, digest, pushed.Spec)
	}
	if got := incomingOf(t, home); !slices.Equal(got, []string{"sha256-used"}) {
		t.Errorf("after the command incoming/ holds %q", got)
	}
	// A layout of the host has no name that the process could use, so the digest goes alone.
	if _, err := l.Remove(t.Context(), def.RemoveRequest{Caller: caller(), Home: home, Profile: "dev", ID: ch.Artifact.ID}); err != nil {
		t.Fatal(err)
	}
	if ch, err := install(out); err != nil || ch.Artifact.Digest != digest || bodies[len(bodies)-1].Spec != "" {
		t.Errorf("the install of a layout = %+v, %v, asked with %+v", ch, err, bodies[len(bodies)-1])
	}
	// What does not verify is refused before the process hears of it.
	asked := len(bodies)
	stranger := signedPack(t, l, filepath.Join(t.TempDir(), "other"), pack, "acme")
	if _, err := install(stranger); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "check 5") || len(bodies) != asked {
		t.Errorf("an artifact of an author that the home does not trust: %v, and the process was asked %d times more", err, len(bodies)-asked)
	}
}

// The index is read by aiopsctl, which verifies its document and keeps it in the home. The manager
// resolves the same request in that document, with no dialer, and names the index in the record
// (ADR-067 decisions 14 and 19).
func TestInstallByIndexBesideAProcess(t *testing.T) {
	t.Parallel()
	m, reg := newMarket(t), ocitest.New(t, ocitest.Options{})
	key := m.index("project", "acme/*")
	e := m.packed(reg, "0.1.0", pack)
	old := listed("acme/logs")
	old.RenamedTo = "acme/connector-x"
	m.publish("project", key, bytesOf(t, document("project", 1, []index.Plugin{e, old}...)))
	var body wire.Request
	beside(t, m.l, m.home, func(_ string, b wire.Request) { body = b })
	ch, err := m.l.Install(t.Context(), def.InstallRequest{Caller: caller(), Home: m.home, Profile: "dev", Spec: "acme/logs"})
	if err != nil || !strings.Contains(strings.Join(ch.Notes, "\n"), "acme/logs was renamed to acme/connector-x") {
		t.Fatalf("Install = %+v, %v", ch, err)
	}
	if body.Spec != "acme/logs" || body.Index != "project" || !strings.HasSuffix(e.Versions[0].Artifact, "@"+body.Digest) {
		t.Errorf("the process was asked for %+v", body)
	}
	h, err := m.l.Home(t.Context(), def.HomeRequest{Home: m.home, Profile: "dev"})
	if err != nil || len(h.Records) != 1 || h.Records[0].Index != "project" {
		t.Errorf("the records %+v, %v; want one of the index project", h.Records, err)
	}
}

// The kernel stops no process of a plugin, so aiopsctl stops the unit whose credential the manager
// revoked, and removes its files once the removal has no unit any more (ADR-067 decision 5). A stop
// that fails is said with its command, as with no process.
func TestAiopsctlStopsTheUnit(t *testing.T) {
	t.Parallel()
	const row = "echo-remote:echo"
	enabled := []launch.Row{{ID: row, Plugin: "acme/echo-remote", Origin: "acme/echo-remote", Enabled: true}}
	for _, c := range []struct {
		name  string
		fails map[string]error
	}{{"stops", nil}, {"fails", map[string]error{"stop": errors.New("the runtime is away")}}} {
		b := newUnitBox()
		b.rows = enabled
		l, home := site(t, b)
		beside(t, l, home, nil)
		b.running, b.fails, b.calls = true, c.fails, nil
		ch, err := l.Remove(t.Context(), def.RemoveRequest{Caller: caller(), Home: home, Profile: "dev", ID: "acme/echo-remote"})
		if !slices.Contains(b.calls, "stop acme/echo-remote") {
			t.Errorf("%s: the runtime was asked for %q", c.name, b.calls)
		}
		_, units := os.Stat(filepath.Join(home, "remote", "units", "acme", "echo-remote"))
		if c.fails == nil && (err != nil || ch.Unit.Outcome != def.UnitStopped || !errors.Is(units, os.ErrNotExist) || strings.Contains(strings.Join(ch.Notes, "\n"), "stay until")) {
			t.Errorf("a removal = %+v, %v, and the unit files: %v", ch, err, units)
		}
		if c.fails != nil && (!errors.Is(err, def.ErrNotStopped) || errors.Is(err, def.ErrSubmission) || !strings.Contains(err.Error(), "the runtime is away") || ch.Unit.Command == "" || units != nil) {
			t.Errorf("a removal whose stop fails = %+v, %v, and the unit files: %v", ch, err, units)
		}
	}
}
