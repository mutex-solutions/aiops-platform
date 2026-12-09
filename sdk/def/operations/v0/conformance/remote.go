// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// RunRemote runs the cases of remote code of operations 0.5 that Run does not run yet,
// each as a subtest of t on a provider of its own: a case joins Run, and the suite
// revision rises with it (ADR-060 decision 10), in the commit whose code makes the
// operations row pass it, since Run is what the statement of the row attests (ADR-060
// decision 50). The fake runs them; the row runs them, each marked expected to fail
// until its code lands (ADR-063 decision 29). Nothing records them (deftest.Ran).
func RunRemote(t *testing.T, mount Mount) {
	id := EchoRemote.ID
	dev := []string{"dev"}
	installed := map[string]Remote{id: {Profiles: dev, Enabled: dev}}
	t.Run("operations.O41 plugin disable and plugin remove of a remote plugin whose submission keeps the change with no confirmed result, and whose stop fails, give ErrSubmission and ErrNotStopped", func(t *testing.T) {
		for _, method := range []string{"Disable", "Remove"} {
			u := use(t, mount, Setup{Socket: operations.ReasonNoAnswer, Remote: installed})
			u.s.Runtime(Runtime{Kernel: "kernel", Running: []string{id}, StopFails: true})
			var ch operations.Change
			var err error
			if method == "Disable" {
				q := u.row(RemoteRow)
				q.ConnectWait, q.Wait = time.Second, time.Second
				ch, err = u.ops.Disable(t.Context(), q)
			} else {
				ch, err = u.ops.Remove(t.Context(), operations.RemoveRequest{Caller: u.caller(), Home: u.s.Home, Profile: "dev", ID: id, ConnectWait: time.Second, Wait: time.Second})
			}
			if !errors.Is(err, operations.ErrSubmission) || !errors.Is(err, operations.ErrNotStopped) || ch.Outcome != operations.RestartRequired ||
				ch.Unit.Outcome != operations.UnitNotStopped || ch.Unit.Command == "" || u.home().Remote.IDs[id].Pin != "" {
				t.Errorf("%s with no answer and a stop that fails: %+v, %v; want ErrSubmission and ErrNotStopped, not-stopped with its command, and the pin deleted", method, ch, err)
			}
		}
	})
	t.Run("operations.O42 plugin remove of a remote plugin whose submission is rolled back keeps its files and its pin and stops nothing", func(t *testing.T) {
		u := use(t, mount, Setup{Result: &reload.WireResult{ID: 8, Status: reload.RolledBack, Generation: 3}, Remote: installed})
		u.s.Runtime(Runtime{Kernel: "kernel", Running: []string{id}})
		before := u.home().Remote
		_, err := u.ops.Remove(t.Context(), operations.RemoveRequest{Caller: u.caller(), Home: u.s.Home, Profile: "dev", ID: id})
		if !errors.Is(err, operations.ErrSubmission) || !reflect.DeepEqual(u.home().Remote, before) || slices.Contains(u.s.Units(), "stop "+id) ||
			!strings.Contains(err.Error(), "rolled back") {
			t.Errorf("Remove rolled back: %v, the runtime called %q; want ErrSubmission, the files and the pin kept and no stop", err, u.s.Units())
		}
	})
}

// The helpers of the cases of remote code of operations 0.5 (ADR-061 decisions 46, 70
// and 71), each of which joined Run in the commit whose code made the operations row pass
// it, with the suite revision raised (ADR-060 decisions 10 and 50).

// start is plugin start of the plugin id.
func (u *user) start(id string) (operations.Started, error) {
	return u.ops.Start(u.t.Context(), operations.StartRequest{Caller: u.caller(), Home: u.s.Home, ID: id})
}

// remotePlugin writes the files of RemotePlugin under Dir/remote and returns that
// directory.
func (u *user) remotePlugin() string {
	u.t.Helper()
	dir := filepath.Join(u.s.Dir, "remote")
	for name, data := range RemotePlugin {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			u.t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			u.t.Fatal(err)
		}
	}
	return dir
}

// remote packs RemotePlugin, signed with the key of an author whom trust.yaml lists for
// acme/* and the runtime remote where sign is true, pushes it to the registry and returns
// the spec that the push answered.
func (u *user) remote(sign bool) string {
	u.t.Helper()
	dir, out := u.remotePlugin(), filepath.Join(u.s.Dir, "remote-artifact")
	pub := u.key("remote-author")
	u.trust(operations.TrustRequest{KeyFile: pub, IDs: []string{"acme/*"}, Runtimes: []string{"remote"}})
	if _, err := u.ops.Pack(u.t.Context(), operations.PackRequest{Caller: u.caller(), Dir: dir, Out: out}); err != nil {
		u.t.Fatal(err)
	}
	if sign {
		if _, err := u.ops.Sign(u.t.Context(), operations.SignRequest{Caller: u.caller(), Out: out, Key: private(pub)}); err != nil {
			u.t.Fatal(err)
		}
	}
	p, err := u.ops.Push(u.t.Context(), operations.PushRequest{Caller: u.caller(), Out: out, Registry: u.s.Registry + "/echo-remote"})
	if err != nil {
		u.t.Fatal(err)
	}
	return p.Spec
}
