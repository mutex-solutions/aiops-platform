// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"os"
	"path/filepath"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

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
