// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"cmp"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content/oci"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/repos"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/signing"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/unit"
)

// Install and remove of remote code (ADR-047 decisions 28 to 31, 35, 42, 43, 46 and 56;
// ADR-020 decisions 31, 32 and 45; G3-D12): what install writes,
// in one write under the lock, from a registry spec; what it refuses with nothing
// written; the closed directories and the label; and what remove deletes once no profile
// names the id.

// remoteFiles returns the plugin directory of remote code of the id, with the manifest
// edited by edit where it is not nil.
func remoteFiles(id string, edit func(string) string) map[string]string {
	files := map[string]string{}
	for k, v := range remotePlugin {
		files[k] = strings.ReplaceAll(v, "acme/echo-remote", id)
	}
	if edit != nil {
		files["plugin.yaml"] = edit(files["plugin.yaml"])
	}
	return files
}

// publisher packs, signs and pushes remote code with one key, which trust.yaml of each
// home that trusts lists for acme/* and the runtimes.
type publisher struct {
	l        Library
	reg      *ocitest.Registry
	key      string // the prefix of the key pair
	runtimes []string
}

func newPublisher(t testing.TB, l Library, runtimes ...string) *publisher {
	t.Helper()
	return &publisher{l: l, reg: ocitest.New(t, ocitest.Options{}), key: generate(t, t.TempDir(), "author"), runtimes: runtimes}
}

// id is the id of the key of p.
func (p *publisher) id(t testing.TB) string {
	t.Helper()
	b, err := os.ReadFile(p.key + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	_, id, err := signing.LoadPublicKey(b)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// trusts lists the key of p in trust.yaml of home for acme/* and its runtimes.
func (p *publisher) trusts(t testing.TB, home string) {
	t.Helper()
	if _, err := p.l.AddTrust(t.Context(), def.TrustRequest{Caller: caller(), Home: home, KeyFile: p.key + ".pub", IDs: []string{"acme/*"}, Runtimes: p.runtimes}); err != nil {
		t.Fatal(err)
	}
}

// publish packs files, signs the artifact with the key of p where sign is true, pushes
// it to the registry of p and returns the spec by digest and the layout.
func (p *publisher) publish(t testing.TB, files map[string]string, sign bool) (string, string) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "artifact")
	if _, err := p.l.Pack(t.Context(), def.PackRequest{Caller: caller(), Dir: pluginDir(t, files), Out: out}); err != nil {
		t.Fatal(err)
	}
	if sign {
		if _, err := p.l.Sign(t.Context(), def.SignRequest{Caller: caller(), Out: out, Key: p.key + ".key"}); err != nil {
			t.Fatal(err)
		}
	}
	pushed, err := p.l.Push(t.Context(), def.PushRequest{Caller: caller(), Out: out, Registry: p.reg.Host + "/echo-remote"})
	if err != nil {
		t.Fatal(err)
	}
	return pushed.Spec, out
}

// install installs spec into the profile of home.
func (p *publisher) install(t testing.TB, home, profile, spec string) (def.Change, error) {
	t.Helper()
	return p.l.Install(t.Context(), def.InstallRequest{Caller: caller(), Home: home, Profile: profile, Spec: spec})
}

// imageRef returns the reference by digest of the image of the layout out in the
// registry of p.
func (p *publisher) imageRef(t *testing.T, out string) string {
	t.Helper()
	d, _ := imageOfLayout(t, out)
	return p.reg.Host + "/echo-remote@" + d.Digest.String()
}

// fingerprint is the SHA-256 of the DER of the certificate in the PEM file p, "" for none.
func fingerprint(t testing.TB, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	blk, _ := pem.Decode(b)
	if blk == nil {
		t.Fatalf("%s holds no PEM block", p)
	}
	if _, err := x509.ParseCertificate(blk.Bytes); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(blk.Bytes)
	return hex.EncodeToString(sum[:])
}

// endpointTable reads remote/sidecars.json of the home.
func endpointTable(t *testing.T, home string) (int, []map[string]string) {
	t.Helper()
	var table struct {
		TableVersion int `json:"tableVersion"`
		Endpoints    []map[string]string
	}
	b, err := os.ReadFile(filepath.Join(home, "remote", "sidecars.json"))
	if err != nil {
		return 0, nil
	}
	if err := json.Unmarshal(b, &table); err != nil {
		t.Fatalf("sidecars.json %s: %v", b, err)
	}
	return table.TableVersion, table.Endpoints
}

// Install of remote code writes, in the one write under the lock, the kept files with
// artifact.json, a record that names the runtime remote and no module, the unit files
// through the renderer, the directory of the instance at 0755 with its files at 0644 and
// the pin through the pair function, remote/kernel/ on first need, and the line of the
// endpoint table with a random attempt, before the lock entry by digest and the bundle
// list; the directories above the instance are closed; and Home reads what it holds.
func TestInstallOfRemoteCode(t *testing.T) {
	t.Parallel()
	t.Run("the files of a remote install", func(t *testing.T) {
		l := Library{Box: newRemoteBox(), LockWait: time.Second}
		p := newPublisher(t, l, "remote")
		home := filepath.Join(t.TempDir(), "home")
		p.trusts(t, home)
		spec, out := p.publish(t, remotePlugin, true)
		ch, err := p.install(t, home, "dev", spec)
		if err != nil || ch.Outcome != def.NotRunning {
			t.Fatalf("Install = %+v, %v", ch, err)
		}
		read := func(rel string) string {
			b, err := os.ReadFile(filepath.Join(home, filepath.FromSlash(rel)))
			if err != nil {
				t.Error(err)
			}
			return string(b)
		}
		art, _, _ := layout(t, out)
		if got := read("profiles/dev/plugins.lock"); got != "lockVersion: 1\nartifacts:\n  - {id: acme/echo-remote, digest: "+art.Digest.String()+"}\n" {
			t.Errorf("plugins.lock = %q; want the entry of acme/echo-remote by its digest", got)
		}
		if read("profiles/dev/profile.yaml") != "bundles: [aiops-core, acme/echo-remote]\n" || read("bundles/acme/echo-remote/bundle.yaml") != remotePlugin["bundle.yaml"] ||
			read("bundles/acme/echo-remote/plugin.yaml") != remoteManifest || read("bundles/acme/echo-remote/artifact.json") == "" {
			t.Error("the bundle list or the kept files differ")
		}
		rec := read("verified/" + strings.Replace(art.Digest.String(), ":", "-", 1) + "/record.yaml")
		if !strings.Contains(rec, "runtimes: [remote]\n") || strings.Contains(rec, "module") {
			t.Errorf("the record %q; want the runtime remote and no module", rec)
		}
		name := unit.Name("acme/echo-remote")
		instance := filepath.Join(home, "remote", "instances", "acme", "echo-remote")
		want, err := unit.Render(unit.Input{ID: "acme/echo-remote", Image: p.imageRef(t, out), Entrypoint: "./echo-remote", Instance: instance, UID: os.Geteuid(), GID: os.Getegid()})
		if err != nil {
			t.Fatal(err)
		}
		for f, b := range want {
			if read("remote/units/acme/echo-remote/"+f) != string(b) {
				t.Errorf("remote/units/acme/echo-remote/%s is not what the renderer writes", f)
			}
		}
		st, _ := os.Stat(instance)
		files, _ := os.ReadDir(instance)
		var names []string
		for _, f := range files {
			info, _ := f.Info()
			names = append(names, fmt.Sprintf("%s %v", f.Name(), info.Mode().Perm()))
		}
		if st == nil || st.Mode().Perm() != 0o755 || !slices.Equal(names, []string{"cert.pem -rw-r--r--", "kernel.pem -rw-r--r--", "key.pem -rw-r--r--"}) {
			t.Errorf("the directory of the instance is %v with %q; want 0755 with its three files at 0644", st, names)
		}
		for _, dir := range []string{"", "remote", "remote/instances", "remote/instances/acme"} {
			if st, err := os.Stat(filepath.Join(home, dir)); err != nil || st.Mode().Perm() != 0o700 {
				t.Errorf("%s/%s is %v, %v; want 0700", home, dir, st, err)
			}
		}
		pin := fingerprint(t, filepath.Join(home, "remote/pins/acme/echo-remote/cert.pem"))
		kernel := fingerprint(t, filepath.Join(home, "remote/kernel/cert.pem"))
		if pin == "" || pin != fingerprint(t, filepath.Join(instance, "cert.pem")) || kernel == "" || kernel != fingerprint(t, filepath.Join(instance, "kernel.pem")) {
			t.Errorf("the pin %s and the kernel's certificate %s; want the instance's certificate pinned and the kernel's copied", pin, kernel)
		}
		version, lines := endpointTable(t, home)
		if version != 1 || len(lines) != 1 || lines[0]["name"] != "acme/echo-remote" || lines[0]["address"] != name+":7443" ||
			!regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(lines[0]["attempt"]) || len(lines[0]) != 3 {
			t.Errorf("sidecars.json: version %d, %v; want the line of acme/echo-remote at %s:7443 with an attempt of 32 hex", version, lines, name)
		}
		order := func(rel string) int {
			return slices.Index(ch.Written, filepath.Join(home, filepath.FromSlash(rel)))
		}
		lock := order("profiles/dev/plugins.lock")
		for _, rel := range []string{"bundles/acme/echo-remote", "remote/units/acme/echo-remote", "remote/kernel", "remote/instances/acme/echo-remote", "remote/pins/acme/echo-remote/cert.pem", "remote/sidecars.json"} {
			if i := order(rel); i < 0 || i > lock || lock > order("profiles/dev/profile.yaml") {
				t.Errorf("%s is written at %d, the lock at %d, of %q; want each before the lock entry and the bundle list", rel, i, lock, ch.Written)
			}
		}
		h, err := l.Home(t.Context(), def.HomeRequest{Caller: caller(), Home: home})
		if r := h.Remote.IDs["acme/echo-remote"]; err != nil || h.Remote.Kernel != kernel || len(h.Remote.IDs) != 1 || !r.Unit || r.Pin != pin || !strings.Contains(r.Endpoint, name+":7443") {
			t.Errorf("Home.Remote = %+v, %v; want the kernel %s and acme/echo-remote with its unit, its line and the pin %s", h.Remote, err, kernel, pin)
		}
	})

	refused := func(t *testing.T, home string, before map[string]string, err error, want string) {
		t.Helper()
		if !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), want) {
			t.Errorf("Install: %v; want a refusal naming %q", err, want)
		}
		if after := tree(t, Home{Dir: home}); !equal(before, after) {
			t.Errorf("the refused install wrote %v; the home held %v", after, before)
		}
	}
	setup := func(t *testing.T, runtimes ...string) (*publisher, string, map[string]string) {
		t.Helper()
		l := Library{Box: newRemoteBox(), LockWait: time.Second}
		p := newPublisher(t, l, runtimes...)
		home := filepath.Join(t.TempDir(), "home")
		p.trusts(t, home)
		return p, home, tree(t, Home{Dir: home})
	}

	t.Run("a registry spec only", func(t *testing.T) {
		p, home, before := setup(t, "remote")
		_, out := p.publish(t, remotePlugin, true)
		_, err := p.install(t, home, "dev", out)
		refused(t, home, before, err, "plugin push")
	})
	t.Run("the profile cli", func(t *testing.T) {
		p, home, before := setup(t, "remote")
		spec, _ := p.publish(t, remotePlugin, true)
		_, err := p.install(t, home, "cli", spec)
		refused(t, home, before, err, "cli")
	})
	t.Run("a second digest", func(t *testing.T) {
		p, home, _ := setup(t, "remote")
		spec, _ := p.publish(t, remotePlugin, true)
		if _, err := p.install(t, home, "dev", spec); err != nil {
			t.Fatal(err)
		}
		other := remoteFiles("acme/echo-remote", nil)
		other["bundle.yaml"] = "- insert: [{id: echo, plugin: acme/echo-remote, roles: [api], enabled: false}]\n"
		spec2, _ := p.publish(t, other, true)
		before := tree(t, Home{Dir: home})
		_, err := p.install(t, home, "ops", spec2)
		refused(t, home, before, err, "another digest")
	})
	t.Run("an unsigned artifact that allowUnsigned lists", func(t *testing.T) {
		p, home, _ := setup(t, "remote")
		trust, err := os.ReadFile(filepath.Join(home, "trust.yaml"))
		if err == nil {
			err = os.WriteFile(filepath.Join(home, "trust.yaml"), append(trust, "allowUnsigned: [acme/echo-remote]\n"...), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
		before := tree(t, Home{Dir: home})
		spec, _ := p.publish(t, remotePlugin, false)
		_, err = p.install(t, home, "dev", spec)
		refused(t, home, before, err, "check 5")
	})
	t.Run("a statement without remote", func(t *testing.T) {
		p, home, before := setup(t, "remote")
		p.l.Box.(*remoteBox).runtimes = true // the gate denies check 10 as boot's does (ADR-020 decision 42)
		spec, _ := handSpec(t, p, "")
		_, err := p.install(t, home, "dev", spec)
		refused(t, home, before, err, "check 10")
	})
	t.Run("the closed directories", func(t *testing.T) {
		p, home, _ := setup(t, "remote")
		for _, d := range []string{"remote", "remote/instances", "remote/instances/acme"} {
			path := filepath.Join(home, d)
			// The premise of the case is a directory that is open, whatever the umask of
			// the host, which decides the mode that os.Mkdir asks for.
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		spec, _ := p.publish(t, remotePlugin, true)
		ch, err := p.install(t, home, "dev", spec)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range []string{"remote", "remote/instances", "remote/instances/acme"} {
			path := filepath.Join(home, d)
			if st, _ := os.Stat(path); st.Mode().Perm() != 0o700 || !slices.ContainsFunc(ch.Notes, func(n string) bool { return strings.Contains(n, path+" to mode 0700") }) {
				t.Errorf("%s is %v with the notes %q; want it set to 0700 and said so", path, st.Mode().Perm(), ch.Notes)
			}
		}
	})
	t.Run("a directory of another owner", func(t *testing.T) {
		p, home, before := setup(t, "remote")
		p.l.host = &host{ids: func() (int, int) { return os.Geteuid() + 1, os.Getegid() }, selinux: func() bool { return false }}
		spec, _ := p.publish(t, remotePlugin, true)
		_, err := p.install(t, home, "dev", spec)
		refused(t, home, before, err, "does not own")
	})
	t.Run("the site uid 65532", func(t *testing.T) {
		p, home, before := setup(t, "remote")
		p.l.host = &host{ids: func() (int, int) { return 65532, os.Getegid() }, selinux: func() bool { return false }}
		spec, _ := p.publish(t, remotePlugin, true)
		_, err := p.install(t, home, "dev", spec)
		refused(t, home, before, err, "65532")
	})
	t.Run("a unit-name collision", func(t *testing.T) {
		p, home, _ := setup(t, "remote")
		other := filepath.Join(home, "remote", "units", "acme", "other-remote")
		if err := os.MkdirAll(other, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(other, unit.Name("acme/echo-remote")+".service"), []byte("[Unit]\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		before := tree(t, Home{Dir: home})
		spec, _ := p.publish(t, remotePlugin, true)
		_, err := p.install(t, home, "dev", spec)
		refused(t, home, before, err, unit.Name("acme/echo-remote"))
	})
	// A write cut off between its staging and its rename, by an error or a kill, leaves
	// .<name>.new and .<name>.restore beside the directory of the unit; no plugin id has
	// such a name, so neither holds a unit name nor is an id of Home.
	t.Run("what a cut-off write left", func(t *testing.T) {
		p, home, _ := setup(t, "remote")
		name := unit.Name("acme/echo-remote")
		for _, left := range []string{".echo-remote.new", ".echo-remote.restore"} {
			dir := filepath.Join(home, "remote", "units", "acme", left)
			if err := os.MkdirAll(filepath.Join(dir, "podman"), 0o700); err != nil {
				t.Fatal(err)
			}
			for _, f := range []string{"compose.yaml", name + ".service", "podman/" + name + ".service"} {
				if err := os.WriteFile(filepath.Join(dir, f), []byte("x\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		spec, _ := p.publish(t, remotePlugin, true)
		if _, err := p.install(t, home, "dev", spec); err != nil {
			t.Errorf("Install beside what a cut-off write left: %v; want it installed", err)
		}
		h, err := p.l.Home(t.Context(), def.HomeRequest{Caller: caller(), Home: home})
		if ids := slices.Sorted(maps.Keys(h.Remote.IDs)); err != nil || !slices.Equal(ids, []string{"acme/echo-remote"}) {
			t.Errorf("Home.Remote.IDs = %q, %v; want acme/echo-remote alone", ids, err)
		}
	})
	t.Run("the label", func(t *testing.T) {
		p, home, _ := setup(t, "remote")
		var calls []string
		labels := map[string]string{}
		p.l.host = &host{ids: func() (int, int) { return os.Geteuid(), os.Getegid() }, selinux: func() bool { return true },
			getLabel: func(path string) (string, error) {
				calls = append(calls, "get "+filepath.Base(path))
				return cmp.Or(labels[path], "unconfined_u:object_r:user_home_t:s0"), nil
			},
			setLabel: func(path, label string) error {
				calls = append(calls, "set "+filepath.Base(path)+" "+label)
				labels[path] = label
				return nil
			}}
		spec, _ := p.publish(t, remotePlugin, true)
		ch, err := p.install(t, home, "dev", spec)
		if err != nil {
			t.Fatal(err)
		}
		var sets []string
		for _, c := range calls {
			if strings.HasPrefix(c, "set ") {
				sets = append(sets, c)
			}
		}
		label := "unconfined_u:object_r:container_file_t:s0"
		if len(sets) != 4 || sets[3] != "set echo-remote "+label || !slices.Contains(sets, "set key.pem "+label) || !slices.Contains(sets, "set cert.pem "+label) ||
			!slices.Contains(sets, "set kernel.pem "+label) || !strings.HasPrefix(calls[len(calls)-1], "get ") {
			t.Errorf("the label calls %q; want the three files, then the directory, labelled %s and every label read back", calls, label)
		}
		dir := filepath.Join(home, "remote", "instances", "acme", "echo-remote")
		if !slices.Contains(ch.Notes, dir+": labelled container_file_t") {
			t.Errorf("the notes %q do not say that %s was labelled", ch.Notes, dir)
		}
	})
	t.Run("a refused label", func(t *testing.T) {
		p, home, before := setup(t, "remote")
		p.l.host = &host{ids: func() (int, int) { return os.Geteuid(), os.Getegid() }, selinux: func() bool { return true },
			getLabel: func(string) (string, error) { return "unconfined_u:object_r:user_home_t:s0", nil },
			setLabel: func(path, _ string) error {
				if filepath.Base(path) == "echo-remote" {
					return fmt.Errorf("setxattr %s: operation not permitted", path)
				}
				return nil
			}}
		spec, _ := p.publish(t, remotePlugin, true)
		_, err := p.install(t, home, "dev", spec)
		if err == nil || !strings.Contains(err.Error(), "operation not permitted") {
			t.Errorf("Install with a refused label: %v; want it to fail naming the path and the error", err)
		}
		if after := tree(t, Home{Dir: home}); !equal(before, after) {
			t.Errorf("a refused label left %v; the home held %v, which the snapshot restores", after, before)
		}
	})
	t.Run("a denial writes nothing", func(t *testing.T) {
		p, home, before := setup(t, "remote")
		spec, _ := p.publish(t, remotePlugin, true)
		p.l.Box.(*remoteBox).deny = []launch.Clause{{Check: 9, Outcome: launch.OutcomeDeny, Reason: "a key that the release does not serve"}}
		_, err := p.install(t, home, "dev", spec)
		refused(t, home, before, err, "check 9")
	})
	t.Run("a second profile at the same digest", func(t *testing.T) {
		p, home, _ := setup(t, "remote")
		spec, _ := p.publish(t, remotePlugin, true)
		if _, err := p.install(t, home, "dev", spec); err != nil {
			t.Fatal(err)
		}
		// a disable in dev revoked the credential: the pin is gone
		if err := os.Remove(filepath.Join(home, "remote", "pins", "acme", "echo-remote", "cert.pem")); err != nil {
			t.Fatal(err)
		}
		before := tree(t, Home{Dir: home})
		ch, err := p.install(t, home, "ops", spec)
		if err != nil {
			t.Fatal(err)
		}
		after := tree(t, Home{Dir: home})
		for f, v := range before {
			if strings.HasPrefix(f, "remote/") && after[f] != v {
				t.Errorf("the install into ops changed %s", f)
			}
		}
		for f := range after {
			if _, ok := before[f]; strings.HasPrefix(f, "remote/") && !ok {
				t.Errorf("the install into ops wrote %s, a revoked pin restored or a credential made again", f)
			}
		}
		if slices.ContainsFunc(ch.Written, func(w string) bool {
			return strings.Contains(w, string(filepath.Separator)+"remote"+string(filepath.Separator))
		}) {
			t.Errorf("the install into ops wrote %q", ch.Written)
		}
	})
	// The reuse writes no unit file, instance or line again, and still checks and closes
	// the directories above the key and labels the instance, as every install of remote
	// code does (ADR-047 decisions 30, 35, 43 and 56).
	t.Run("a second profile at the same digest closes and labels", func(t *testing.T) {
		p, home, _ := setup(t, "remote")
		spec, _ := p.publish(t, remotePlugin, true)
		if _, err := p.install(t, home, "dev", spec); err != nil {
			t.Fatal(err)
		}
		dirs := []string{".", "remote", "remote/instances", "remote/instances/acme"}
		for _, d := range dirs {
			if err := os.Chmod(filepath.Join(home, d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		labels := map[string]string{}
		p.l.host = &host{ids: func() (int, int) { return os.Geteuid(), os.Getegid() }, selinux: func() bool { return true },
			getLabel: func(path string) (string, error) {
				return cmp.Or(labels[path], "unconfined_u:object_r:user_home_t:s0"), nil
			},
			setLabel: func(path, label string) error { labels[path] = label; return nil }}
		ch, err := p.install(t, home, "ops", spec)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range dirs {
			path := filepath.Join(home, d)
			if st, _ := os.Stat(path); st.Mode().Perm() != 0o700 || !slices.ContainsFunc(ch.Notes, func(n string) bool { return strings.Contains(n, "set "+path+" to mode 0700") }) {
				t.Errorf("%s is %v with the notes %q; want it set to 0700 and said so", path, st.Mode().Perm(), ch.Notes)
			}
		}
		dir := filepath.Join(home, "remote", "instances", "acme", "echo-remote")
		if labels[dir] != "unconfined_u:object_r:container_file_t:s0" || !slices.Contains(ch.Notes, dir+": labelled container_file_t") {
			t.Errorf("the label of %s is %q with the notes %q; want container_file_t written and said so", dir, labels[dir], ch.Notes)
		}
	})
	t.Run("two remote plugins share the kernel pair", func(t *testing.T) {
		p, home, _ := setup(t, "remote")
		spec, _ := p.publish(t, remotePlugin, true)
		if _, err := p.install(t, home, "dev", spec); err != nil {
			t.Fatal(err)
		}
		kernel := tree(t, Home{Dir: filepath.Join(home, "remote", "kernel")})
		spec2, _ := p.publish(t, remoteFiles("acme/other-remote", nil), true)
		if _, err := p.install(t, home, "dev", spec2); err != nil {
			t.Fatal(err)
		}
		_, lines := endpointTable(t, home)
		if !equal(kernel, tree(t, Home{Dir: filepath.Join(home, "remote", "kernel")})) || len(lines) != 2 || lines[0]["name"] != "acme/echo-remote" || lines[1]["name"] != "acme/other-remote" {
			t.Errorf("the second remote plugin changed the kernel's pair or the table %v; want the pair kept and two lines sorted by name", lines)
		}
	})
}

// Install keeps no plan note when the write fails and restores the snapshot: the note
// that says it removed a leftover belongs to a write that kept its files
// (§4 (bw) N2; ADR-047 decision 10; ADR-061 decision 17).
func TestInstallDropsPlanNotesOfARestoredWrite(t *testing.T) {
	t.Parallel()
	l := Library{Box: newRemoteBox(), LockWait: time.Second}
	p := newPublisher(t, l, "remote")
	home := filepath.Join(t.TempDir(), "home")
	p.trusts(t, home)
	leftover := filepath.Join(home, "bundles", "acme", "echo-remote", "stale")
	if err := os.MkdirAll(filepath.Dir(leftover), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(leftover, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	spec, _ := p.publish(t, remotePlugin, true)
	l.host = &host{ids: func() (int, int) { return os.Geteuid(), os.Getegid() }, selinux: func() bool { return true },
		getLabel: func(string) (string, error) { return "unconfined_u:object_r:user_home_t:s0", nil },
		setLabel: func(p string, _ string) error {
			if filepath.Base(p) == "echo-remote" {
				return fmt.Errorf("setxattr %s: operation not permitted", p)
			}
			return nil
		}}
	before := tree(t, Home{Dir: home})
	ch, err := l.Install(t.Context(), def.InstallRequest{Caller: caller(), Home: home, Profile: "dev", Spec: spec})
	if err == nil || !strings.Contains(err.Error(), "operation not permitted") {
		t.Fatalf("Install with a refused label: %+v, %v; want the refusal of the label", ch, err)
	}
	if slices.ContainsFunc(ch.Notes, func(n string) bool { return strings.Contains(n, "leftover") }) {
		t.Errorf("notes %q; want no note that says a leftover was removed once the write is restored", ch.Notes)
	}
	if _, serr := os.Stat(leftover); serr != nil {
		t.Errorf("the leftover %s is gone after the refused label: %v; want it restored", leftover, serr)
	}
	if after := tree(t, Home{Dir: home}); !equal(before, after) {
		t.Errorf("the refused label left %v; the home held %v, which the snapshot restores", after, before)
	}
}

// The notes of closed() say that a directory of another mode was set to 0700 before the
// snapshot, and the change stays when a refusal restores the home: install keeps them on
// a restored write, as Start and RenewKernel do (ADR-047 decision 30; s2b report §4 (bx)
// O7).
func TestInstallKeepsClosedDirNotesOfARestoredWrite(t *testing.T) {
	l := Library{Box: newRemoteBox(), LockWait: time.Second}
	p := newPublisher(t, l, "remote")
	home := filepath.Join(t.TempDir(), "home")
	p.trusts(t, home)
	instances := filepath.Join(home, "remote", "instances")
	if err := errors.Join(os.MkdirAll(instances, 0o755), os.Chmod(instances, 0o755), os.Chmod(filepath.Join(home, "remote"), 0o700)); err != nil {
		t.Fatal(err)
	}
	spec, _ := p.publish(t, remotePlugin, true)
	l.host = &host{ids: func() (int, int) { return os.Geteuid(), os.Getegid() }, selinux: func() bool { return true },
		getLabel: func(string) (string, error) { return "unconfined_u:object_r:user_home_t:s0", nil },
		setLabel: func(p string, _ string) error {
			if filepath.Base(p) == "echo-remote" {
				return fmt.Errorf("setxattr %s: operation not permitted", p)
			}
			return nil
		}}
	ch, err := l.Install(t.Context(), def.InstallRequest{Caller: caller(), Home: home, Profile: "dev", Spec: spec})
	if err == nil || !strings.Contains(err.Error(), "operation not permitted") {
		t.Fatalf("Install with a refused label: %+v, %v; want the refusal of the label", ch, err)
	}
	closed := "set " + instances + " to mode 0700"
	st, serr := os.Stat(instances)
	if serr != nil || st.Mode().Perm() != 0o700 || !slices.ContainsFunc(ch.Notes, func(n string) bool { return strings.Contains(n, closed) }) {
		t.Errorf("%s is %v, %v with the notes %q; want it at mode 0700 and the note %q once the write is restored", instances, st.Mode().Perm(), serr, ch.Notes, closed)
	}
}

// The notes of closed() say that a directory of another mode was set to 0700 before the
// snapshot, and that change stays when a later chmod, pairs or withLine fails: closed,
// remoteChanges, Install, Start and RenewKernel keep them, and restore no note of an
// uncommitted write (ADR-047 decision 30; s2b report §4 (by) 2).
func TestClosedNotesSurviveLaterFailures(t *testing.T) {
	t.Parallel()
	hasNote := func(notes []string, path string) bool {
		note := "set " + path + " to mode 0700"
		return slices.ContainsFunc(notes, func(n string) bool { return strings.Contains(n, note) })
	}
	l := Library{Box: newRemoteBox(), LockWait: time.Second}
	p := newPublisher(t, l, "remote")
	spec, _ := p.publish(t, remotePlugin, true)

	// A malformed endpoint table refuses the write in remoteChanges after closed() closed
	// the directories above the instance.
	home := filepath.Join(t.TempDir(), "home")
	p.trusts(t, home)
	instances := filepath.Join(home, "remote", "instances")
	if err := errors.Join(os.MkdirAll(instances, 0o755), os.Chmod(instances, 0o755), os.Chmod(filepath.Join(home, "remote"), 0o700),
		os.WriteFile(filepath.Join(home, "remote", "sidecars.json"), []byte(`{"tableVersion":1,"endpoints":[]} trailing`), 0o600)); err != nil {
		t.Fatal(err)
	}
	ch, err := p.install(t, home, "dev", spec)
	st, serr := os.Stat(instances)
	if serr != nil {
		t.Fatal(serr)
	}
	if !errors.Is(err, def.ErrRefused) || st.Mode().Perm() != 0o700 || len(ch.Written) != 0 || !hasNote(ch.Notes, instances) {
		t.Errorf("Install over a malformed endpoint table = %+v, %v, mode %v; want ErrRefused, nothing written and the closed note of %s", ch, err, st.Mode().Perm(), instances)
	}

	// A kernel pair that is not whole refuses the write in remoteChanges after closed().
	home2 := filepath.Join(t.TempDir(), "home")
	p.trusts(t, home2)
	instances2 := filepath.Join(home2, "remote", "instances")
	if err := errors.Join(os.MkdirAll(instances2, 0o755), os.Chmod(instances2, 0o755), os.Chmod(filepath.Join(home2, "remote"), 0o700),
		os.MkdirAll(filepath.Join(home2, "remote", "kernel"), 0o700), os.WriteFile(filepath.Join(home2, "remote", "kernel", "key.pem"), []byte("key"), 0o600)); err != nil {
		t.Fatal(err)
	}
	ch, err = p.install(t, home2, "dev", spec)
	st, serr = os.Stat(instances2)
	if serr != nil {
		t.Fatal(serr)
	}
	if !errors.Is(err, def.ErrRefused) || st.Mode().Perm() != 0o700 || len(ch.Written) != 0 || !hasNote(ch.Notes, instances2) {
		t.Errorf("Install over a kernel pair that is not whole = %+v, %v, mode %v; want ErrRefused, nothing written and the closed note of %s", ch, err, st.Mode().Perm(), instances2)
	}

	// closed() keeps the note of a directory it closed when a later directory fails to
	// stat.
	home3 := filepath.Join(t.TempDir(), "home")
	if err := errors.Join(os.Mkdir(home3, 0o755), os.Chmod(home3, 0o755), os.Symlink("remote", filepath.Join(home3, "remote"))); err != nil {
		t.Fatal(err)
	}
	notes, cerr := closed(Home{Dir: home3}, "acme/echo-remote", os.Geteuid())
	if cerr == nil || !hasNote(notes, home3) {
		t.Errorf("closed with a later stat that fails = %q, %v; want the error and the closed note of %s", notes, cerr, home3)
	}

	// Start keeps the closed note when closed() fails after closing the home, and keeps no
	// note of a credential that was not written.
	b := newUnitBox()
	l2, home4 := site(t, b)
	acme4 := filepath.Join(home4, "remote", "instances", "acme")
	if err := errors.Join(os.Chmod(home4, 0o755), os.RemoveAll(acme4), os.Symlink("acme", acme4)); err != nil {
		t.Fatal(err)
	}
	s, err := start(t, l2, home4, nil)
	if err == nil || !hasNote(s.Change.Notes, home4) || slices.Contains(s.Change.Notes, "a new credential was made for acme/echo-remote") {
		t.Errorf("Start with a later stat that fails = %+v, %v; want an error, the closed note of %s and no credential note", s.Change, err, home4)
	}

	// RenewKernel keeps the closed note when closed() fails after closing the home, and
	// keeps no note of a kernel pair that was not written.
	b5 := newUnitBox()
	l5, home5 := site(t, b5)
	acme5 := filepath.Join(home5, "remote", "instances", "acme")
	if err := errors.Join(os.Chmod(home5, 0o755), os.RemoveAll(acme5), os.Symlink("acme", acme5)); err != nil {
		t.Fatal(err)
	}
	r, err := l5.RenewKernel(t.Context(), def.RenewKernelRequest{Caller: caller(), Home: home5})
	if err == nil || r.Fingerprint != "" || len(r.Change.Written) != 0 || !hasNote(r.Change.Notes, home5) ||
		slices.ContainsFunc(r.Change.Notes, func(n string) bool { return strings.HasPrefix(n, "a new kernel pair was made") }) {
		t.Errorf("RenewKernel with a later stat that fails = %+v, %v; want an error, no fingerprint, nothing written, the closed note of %s and no new-pair note", r, err, home5)
	}
}

// handSpec pushes an artifact of acme/echo-remote packed by hand, whose statement names
// the runtimes of p and the subject subject, the hex of its digest where "", signed with
// the key of p, and returns its spec.
func handSpec(t *testing.T, p *publisher, subject string) (string, string) {
	t.Helper()
	layers := []blob{{layerManifest, []byte(remoteManifest), title("plugin.yaml")}, {layerBundle, []byte(remotePlugin["bundle.yaml"]), title("bundle.yaml")}}
	d := "sha256:" + strings.Repeat("ab", 32)
	layers = append(layers, imageLayer(fmt.Sprintf(`{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"%s","size":1244}`, d), d))
	out := filepath.Join(t.TempDir(), "artifact")
	m, raw, err := manifestOf(artifactType, nil, nil, layers)
	st := def.Statement("acme/echo-remote", "0.1.0", cmp.Or(subject, m.Digest.Encoded()), nil, nil, nil)
	if err == nil {
		err = writeLayout(t.Context(), out, m, raw, layers, "0.1.0", st, nil)
	}
	// Signed as plugin sign signs, but for a statement of another subject, which plugin
	// sign refuses to sign.
	k, kerr := privateKey(caller(), p.key+".key")
	s, serr := oci.NewWithContext(t.Context(), out)
	err = errors.Join(err, kerr, serr)
	for _, b := range []struct {
		predicateType string
		statement     []byte
	}{{signURI, signatureOf("acme/echo-remote@0.1.0", m.Digest.Encoded())}, {attestationURI, st}} {
		if err == nil {
			var signed []byte
			if signed, err = signing.SignStatement(k, b.statement); err == nil {
				_, err = pushBundle(t.Context(), s, &m, b.predicateType, signed)
			}
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	// The layout holds no image, so the artifact and its referrers are copied alone.
	repo, err := repos.Open(caller(), p.reg.Host+"/echo-remote")
	if err == nil {
		src, desc, oerr := openLayout(t.Context(), out)
		if err = oerr; err == nil {
			_, err = oras.ExtendedCopy(t.Context(), src, desc.Digest.String(), repo, "0.1.0", oras.DefaultExtendedCopyOptions)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	return "oci://" + p.reg.Host + "/echo-remote@" + m.Digest.String(), out
}

// Check 5 and check 10 of the shared verification refuse a remote artifact before
// install reads anything else of it, and write nothing (ADR-020 decisions 31 and 38):
// a signer that trust.yaml lists for packs alone, or for inproc alone; an id under a
// reserved owner, signed with a key that trust.yaml lists for acme/* and that is not the one that
// the binary carries as its release key; and an attestation of another digest. The same id signed
// by the release key installs, with no signer of it in trust.yaml (ADR-067 decision 20).
func TestInstallOfRemoteCodeRefusesWithCheck5And10(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		runtimes []string
		id       string
		release  bool
		want     string
	}{
		"a signer for packs alone":               {nil, "acme/echo-remote", false, "check 5"},
		"a signer for inproc alone":              {[]string{"inproc"}, "acme/echo-remote", false, "check 5"},
		"a reserved owner":                       {[]string{"remote"}, "aiops/echo-remote", false, "check 5"},
		"an aiops/ id signed by the release key": {[]string{"remote"}, "aiops/echo-remote", true, ""},
	} {
		t.Run(name, func(t *testing.T) {
			b := newRemoteBox()
			l := Library{Box: b, LockWait: time.Second}
			p := newPublisher(t, l, c.runtimes...)
			home := filepath.Join(t.TempDir(), "home")
			p.trusts(t, home)
			if c.release {
				pub, err := os.ReadFile(p.key + ".pub")
				if err != nil {
					t.Fatal(err)
				}
				b.releaseKey = pub
			}
			before := tree(t, Home{Dir: home})
			spec, _ := p.publish(t, remoteFiles(c.id, nil), true)
			_, err := p.install(t, home, "dev", spec)
			if c.want == "" {
				if h, herr := l.Home(t.Context(), def.HomeRequest{Home: home, Profile: "dev"}); err != nil || herr != nil || len(h.Locked) != 1 || len(h.Records) != 1 || h.Records[0].Signer != p.id(t) {
					t.Errorf("%s: %v; want it installed, with the id of the key in its record: %+v, %v", name, err, h, herr)
				}
				return
			}
			if !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), c.want) || !equal(before, tree(t, Home{Dir: home})) {
				t.Errorf("%s: %v; want a refusal with %s and nothing written", name, err, c.want)
			}
		})
	}
	t.Run("an attestation of another digest", func(t *testing.T) {
		l := Library{Box: newRemoteBox(), LockWait: time.Second}
		p := newPublisher(t, l, "remote")
		home := filepath.Join(t.TempDir(), "home")
		p.trusts(t, home)
		before := tree(t, Home{Dir: home})
		spec, _ := handSpec(t, p, strings.Repeat("cd", 32))
		_, err := p.install(t, home, "dev", spec)
		if !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "check 10") || !equal(before, tree(t, Home{Dir: home})) {
			t.Errorf("an attestation of another digest: %v; want a refusal with check 10 and nothing written", err)
		}
	})
}

// Remove of remote code deletes, once no profile names the id, its unit files, the
// directory of its instance, its pin and its line of the endpoint table, and
// remote/kernel/ with the last remote plugin of the site (ADR-047 decisions 28 and 35), on
// a toolbox that carries Unit, whose stop finds no unit running.
func TestRemoveOfRemoteCode(t *testing.T) {
	t.Parallel()
	installed := func(t *testing.T, ids ...string) (*publisher, string) {
		t.Helper()
		l := Library{Box: newUnitBox(), LockWait: time.Second}
		p := newPublisher(t, l, "remote")
		home := filepath.Join(t.TempDir(), "home")
		p.trusts(t, home)
		for _, id := range ids {
			spec, _ := p.publish(t, remoteFiles(id, nil), true)
			if _, err := p.install(t, home, "dev", spec); err != nil {
				t.Fatal(err)
			}
		}
		return p, home
	}
	remove := func(t *testing.T, p *publisher, home, profile, id string) {
		t.Helper()
		if _, err := p.l.Remove(t.Context(), def.RemoveRequest{Caller: caller(), Home: home, Profile: profile, ID: id}); err != nil {
			t.Fatal(err)
		}
	}
	gone := func(t *testing.T, home, id string) {
		t.Helper()
		for _, d := range []string{"remote/units/", "remote/instances/", "remote/pins/", "bundles/"} {
			if _, err := os.Stat(filepath.Join(home, d+id)); !os.IsNotExist(err) {
				t.Errorf("%s%s stays: %v", d, id, err)
			}
		}
		_, lines := endpointTable(t, home)
		if slices.ContainsFunc(lines, func(l map[string]string) bool { return l["name"] == id }) {
			t.Errorf("sidecars.json keeps the line of %s: %v", id, lines)
		}
	}
	t.Run("remove deletes the files of the last remote plugin", func(t *testing.T) {
		p, home := installed(t, "acme/echo-remote")
		remove(t, p, home, "dev", "acme/echo-remote")
		gone(t, home, "acme/echo-remote")
		if _, err := os.Stat(filepath.Join(home, "remote", "kernel")); !os.IsNotExist(err) {
			t.Errorf("remote/kernel/ stays after the last remote plugin: %v", err)
		}
	})
	t.Run("remove leaves the kernel to another remote plugin", func(t *testing.T) {
		p, home := installed(t, "acme/echo-remote", "acme/other-remote")
		other := tree(t, Home{Dir: filepath.Join(home, "remote")})
		remove(t, p, home, "dev", "acme/echo-remote")
		gone(t, home, "acme/echo-remote")
		after := tree(t, Home{Dir: filepath.Join(home, "remote")})
		for f, v := range other {
			if !strings.Contains(f, "echo-remote") && f != "sidecars.json" && after[f] != v {
				t.Errorf("remote/%s of the other plugin or of the kernel changed", f)
			}
		}
		if _, lines := endpointTable(t, home); len(lines) != 1 || lines[0]["name"] != "acme/other-remote" {
			t.Errorf("sidecars.json holds %v; want the line of acme/other-remote alone", lines)
		}
	})
	t.Run("remove keeps what another profile names", func(t *testing.T) {
		// One artifact into two profiles: a second pack builds another image, so another
		// digest, which install refuses beside the first (ADR-047 decision 7).
		p, home := installed(t)
		spec, _ := p.publish(t, remotePlugin, true)
		for _, profile := range []string{"dev", "ops"} {
			if _, err := p.install(t, home, profile, spec); err != nil {
				t.Fatal(err)
			}
		}
		// No enabled row of a profile names the plugin, so remove revokes its credential
		// and keeps the rest that ops names (ADR-061 decision 49).
		before := tree(t, Home{Dir: filepath.Join(home, "remote")})
		delete(before, "pins/acme/echo-remote/cert.pem")
		remove(t, p, home, "dev", "acme/echo-remote")
		if after := tree(t, Home{Dir: filepath.Join(home, "remote")}); !equal(before, after) {
			t.Errorf("remove from dev changed remote/ but the pin while ops installs the plugin: %v, was %v", after, before)
		}
	})
}
