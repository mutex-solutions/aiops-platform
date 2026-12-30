// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/signing"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/trust"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/unit"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// The unit of a remote plugin: plugin start, the stop of plugin disable and plugin
// remove, and plugin renew-kernel (ADR-061 decisions 45, 46, 48, 49, 70 and 73; ADR-047
// decisions 30, 33, 36, 37, 44, 51, 56 and 69; ADR-020 decision 46). Each writes the home
// under the lock in a write phase alone and reaches the container runtime through Unit of
// the toolbox with no lock held (ADR-061 decision 19, its note of 2026-11-27).

// attachWait is the wait after an attach that takes the kernel container out of the
// no-network mode, on Docker alone: the bound of ADR-047 decision 51, read in the Go
// resolver of go1.26.8.
const attachWait = 5 * time.Second

// locked is what the home holds of an installed remote plugin id, held to its lock as
// boot holds it at check 5: the digest of the image that its kept artifact.json pins,
// the words of its entrypoint and the repository that its unit names; its kept
// plugin.yaml; and the network allow-list of its unit, nil for none.
type locked struct {
	id, image, entrypoint, repo string
	pm                          pluginYAML
	egress                      *unit.Egress
}

// check5 evaluates check 5 on the installed artifact of the remote plugin id as boot
// does, with no signature verified (ADR-020 decision 46): the kept files against the
// digest that a lock of the home names, the record against the kept manifest, the
// reserved-owner clause, and the recorded signer against the present trust.yaml for the
// id and the runtime remote. It returns the reason of a denial, "" where it passes.
func (l Library) check5(ctx context.Context, h Home, id string) (locked, string) {
	in := locked{id: id}
	locks := h.glob("profiles/*/plugins.lock")
	digest := ""
	for _, p := range locks {
		var lock struct{ Artifacts []def.Locked }
		if readYAML(p, &lock) == nil {
			if i := slices.IndexFunc(lock.Artifacts, func(e def.Locked) bool { return e.ID == id }); i >= 0 {
				digest = lock.Artifacts[i].Digest
			}
		}
	}
	raw, err := os.ReadFile(h.path("bundles/" + id + "/artifact.json"))
	switch {
	case digest == "":
		return in, "no plugins.lock of the home names " + id
	case err != nil:
		return in, "the kept artifact.json of " + id + " does not read"
	case fmt.Sprintf("sha256:%x", sha256.Sum256(raw)) != digest:
		return in, fmt.Sprintf("the kept artifact.json of %s is not the locked digest %s", id, digest)
	}
	var m ocispec.Manifest
	var pm pluginYAML
	b, err := os.ReadFile(h.path("bundles/" + id + "/plugin.yaml"))
	if err == nil {
		err = yaml.Unmarshal(b, &pm)
	}
	if err == nil {
		err = json.Unmarshal(raw, &m)
	}
	if err == nil {
		if i := layer(m, layerImage); i != nil {
			in.image = i.Annotations[imageDigestKey]
		}
		if ml := layer(m, layerManifest); ml == nil || ml.Digest.String() != fmt.Sprintf("sha256:%x", sha256.Sum256(b)) {
			err = errors.New("the kept plugin.yaml is not the one of the locked artifact")
		}
	}
	var rec struct {
		Digest, Signer, ID, Index string
		Runtimes, Attestations    []string `yaml:",flow"`
	}
	if err == nil {
		err = readYAML(h.path("verified/"+strings.Replace(digest, ":", "-", 1)+"/record.yaml"), &rec)
	}
	owner, _, _ := strings.Cut(id, "/")
	switch {
	case err != nil:
		return in, "the kept files of " + id + " do not read as install keeps them"
	case pm.ID != id || rec.ID != id || rec.Digest != digest || !slices.Contains(rec.Runtimes, "remote") || !slices.Contains(pm.Runtimes, "remote") || in.image == "":
		return in, "the record of " + digest + " is not the record of the remote code " + id + " that the kept manifest names"
	case rec.Signer == "unsigned" || rec.Signer == "":
		return in, "the record names no signer, and allowUnsigned covers no remote code"
	}
	in.entrypoint, in.pm = pm.Entrypoint, pm
	t, err := h.readTrust()
	if err != nil && h.trustFile != "" {
		return in, strings.TrimPrefix(err.Error(), def.ErrRefused.Error()+": ")
	}
	if owner == "aiops" || owner == "contrib" {
		rel, rerr := l.Box.Release(ctx, "")
		_, key, kerr := signing.LoadPublicKey(rel.Key)
		if rerr != nil || kerr != nil || key != rec.Signer {
			return in, fmt.Sprintf("%s is under the reserved owner %s, and its signer %s is not the release key the binary carries", id, owner, rec.Signer)
		}
	} else if err != nil || !slices.ContainsFunc(t.Signers, func(s def.Signer) bool { return s.KeyID == rec.Signer && trust.Covers(s, id, []string{"remote"}) }) {
		return in, fmt.Sprintf("the record names the signer %s, which trust.yaml does not list for %s and the runtime remote", rec.Signer, id)
	}
	if err != nil {
		return in, "trust.yaml does not read"
	}
	if why := cmp.Or(t.Unlisted(rec.Index, id), t.Lacks(rec.Signer, id, []string{"remote"}, rec.Attestations), t.Index(rec.Index).Lacks(rec.Attestations)); why != "" {
		return in, "the locked artifact " + why
	}
	return in, ""
}

// held holds the unit files of the home to what install renders for the locked artifact
// in, the repository taken from the fragment itself and never the digest (ADR-061
// decision 45), and returns what install renders and what differs, "" for none. The image
// is read by the decoder of YAML, so the quotes that the encoder chose, as for a registry named by an IPv6
// literal, are not part of it, and each $$ is the $ that the renderer escaped.
func (l Library) held(h Home, in *locked) (map[string][]byte, string) {
	dir := h.path("remote/units/" + in.id)
	cur, _ := os.ReadFile(filepath.Join(dir, "compose.yaml"))
	var f struct {
		Services map[string]struct{ Image string }
	}
	_ = yaml.Unmarshal(cur, &f)
	in.repo, _, _ = strings.Cut(strings.ReplaceAll(f.Services["instance"].Image, "$$", "$"), "@")
	uid, gid := l.system().ids()
	files, err := unit.Render(unit.Input{ID: in.id, Image: in.repo + "@" + in.image, Entrypoint: in.entrypoint, Instance: h.path("remote/instances/" + in.id), UID: uid, GID: gid, Egress: in.egress})
	if err != nil {
		return nil, err.Error()
	}
	var found []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			found = append(found, filepath.ToSlash(rel))
		}
		return err
	})
	for _, f := range found {
		if _, ok := files[f]; !ok {
			return files, f + " is no file of the unit"
		}
	}
	for _, f := range slicesSorted(files) {
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f)))
		switch {
		case err != nil:
			return files, f + " is missing"
		case !bytes.Equal(b, files[f]):
			i := 0
			for i < len(b) && i < len(files[f]) && b[i] == files[f][i] {
				i++
			}
			return files, fmt.Sprintf("%s differs at byte %d", f, i)
		}
	}
	return files, ""
}

func slicesSorted(m map[string][]byte) []string {
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// kernelNetwork is the network of the kernel container of the home dir on Podman:
// aiops-kernel- and the first 16 hexadecimal digits of the SHA-256 of its absolute path
// (ADR-047 decision 69, its note of 2026-12-07).
func kernelNetwork(dir string) string {
	sum := sha256.Sum256([]byte(dir))
	return "aiops-kernel-" + hex.EncodeToString(sum[:])[:16]
}

// ours reports whether st names a running container of the unit name that binds the
// directory of the instance of id in h: one that binds another directory is the instance
// of another home on the engine, since the unit name is a function of the id alone, and
// no unit of this home (ADR-047 decisions 33, 37 and 46).
func ours(h Home, id string, st launch.UnitReport) bool {
	c := st.Container
	return c != nil && c.Running && slices.ContainsFunc(c.Binds, func(b launch.Bind) bool { return b.Source == h.path("remote/instances/"+id) })
}

// podman reports whether the runtime of the report is Podman, by the component that
// its server names (ADR-061 decision 47, its note of 2026-12-07).
func podman(r launch.UnitReport) bool { return strings.HasPrefix(r.Runtime.Engine, "Podman") }

// worded is the refusal of a check of Unit start, in the words of ADR-061 decision 45 and
// its notes of 2026-11-28 and 2026-12-07 (G3-D13): first-party words, and of what the
// runtime supplied names and numbers alone.
func worded(x *launch.UnitRefusal, id, home, pinned string) error {
	did := "nothing was started"
	if x.Stopped {
		did = "the instance that this run started was stopped"
	}
	found := strings.Join(x.Found, ", ")
	of := fmt.Sprintf("a network named %s exists and is not the network of the unit of %s of %s: ", x.Object, id, home)
	notUnit := fmt.Sprintf("a container named %s runs and is not the unit of %s of %s: ", x.Object, id, home)
	if x.Point == launch.PointNotUnit && slices.Contains(x.Found, "not running") {
		notUnit = fmt.Sprintf("a container named %s is not the unit of %s of %s: ", x.Object, id, home)
	}
	what := map[string]string{
		launch.PointInternal:    of + "it is not internal",
		launch.PointHostAddress: of + "the host holds the address " + found + " in it",
		launch.PointMember:      of + found + " is a member and is neither the instance nor the kernel container of " + home,
		launch.PointBackend:     of + "the network backend of the runtime is " + found + ", not netavark",
		launch.PointDriver:      of + "its driver is " + found + ", not bridge",
		launch.PointIPv6:        of + "it has IPv6",
		launch.PointResolver:    of + "it has no resolver",
		launch.PointSubnets:     of + "it has " + found + " subnets, not one",
		launch.PointOptions:     of + "it has the options " + found,
		launch.PointImage:       notUnit + "the runtime reports " + found + ", but the unit pins " + pinned,
		launch.PointUser:        notUnit + "another user, " + found,
		launch.PointBinds:       notUnit + "another bind, " + found,
		launch.PointNotUnit:     notUnit + found,
		launch.PointKernels:     "two running containers bind " + x.Object + ": " + found,
	}[x.Point]
	switch {
	case x.Unreported:
		what = "the container runtime does not report " + x.Point + " of " + x.Object
	case x.Point == launch.PointUID:
		who := "the site user's"
		if found == "0" {
			who = "root"
		}
		what = fmt.Sprintf("the instance of %s runs as the uid %s on the host, which is %s", id, found, who)
	case what == "":
		what = fmt.Sprintf("the check %s of %s fails: %s", x.Point, x.Object, found)
	}
	return refused("%s: %s", what, did)
}

// Start is plugin start (ADR-061 decisions 45 and 46, its notes of 2026-11-28 and
// 2026-12-07; G3-D13). First it reads the state of the unit: a host with no container
// runtime, and rootful Podman, end there with nothing written; a read that fails
// otherwise answers the refusal of check 5 or of unit files that are not what install
// renders, where there is one, before its own error. Then, under the lock, it evaluates check 5 on
// the locked artifact, holds the unit files to what install renders, checks and closes
// the directories above the instance, writes a new pair and pin where the pin is absent
// and the line of the endpoint table where the table lacks it, and labels the directory
// of the instance. With no lock it starts the unit through Unit, after a stop where it
// made a new pair while the instance ran, a stop that fails keeping the pair and naming
// the restart of the target, words a refusal of Unit, reads the digest of the
// running container back, and waits on Docker after the attach that takes the kernel
// container out of the no-network mode.
func (l Library) Start(ctx context.Context, r def.StartRequest) (def.Started, error) {
	h, err := l.home(r.Home, r.Trust)
	if err != nil {
		return def.Started{}, err
	}
	out := def.Started{ID: r.ID}
	none := func() error {
		return refused("%s holds no unit of %s: no remote artifact of that id is installed", h.Dir, r.ID)
	}
	if !trust.OKID(r.ID) {
		return out, none()
	}
	// A host with no container runtime ends at the state read, before the refusal of an id
	// with no unit (ADR-061 decision 45, its note of 2026-12-07).
	st, err := l.Box.Unit(ctx, launch.UnitRequest{Home: h.Dir, ID: r.ID, Action: "state"})
	if errors.Is(err, launch.ErrNoRuntime) || errors.Is(err, launch.ErrNotCarried) {
		return out, err
	}
	if err == nil {
		out.Target = st.Target
		if podman(st) && !st.Runtime.Rootless { // the state of step 1 reports it, so nothing is written
			return out, fmt.Errorf("%w: podman: rootful Podman runs no unit of remote code", launch.ErrNoRuntime)
		}
	}
	if _, serr := os.Stat(h.path("remote/units/" + r.ID + "/compose.yaml")); errors.Is(serr, fs.ErrNotExist) {
		return out, none()
	}
	var in locked
	var files map[string][]byte // the unit files, where its allow-list changed
	var said []string           // of the allow-list
	// gate makes the checks that come before anything is written: check 5 on the locked
	// artifact, and the unit files held to what install renders.
	gate := func() (err error) {
		in, files, said, err = l.unitFiles(ctx, h, r.ID, rowRef{})
		return err
	}
	if err != nil { // a fragment that the runtime does not read meets the gate first
		return out, cmp.Or(gate(), err)
	}
	running := ours(h, r.ID, st)
	var made bool
	var kept, notes []string
	label := func() error {
		n, err := l.system().label(h.path("remote/instances/" + r.ID))
		notes = append(notes, n...)
		return err
	}
	done, err := h.Write(ctx, Write{Command: "plugin start " + r.ID,
		Plan: func() ([]Change, error) {
			if _, err := os.Stat(h.path("remote/units/" + r.ID)); err != nil {
				return nil, refused("%s holds no unit of %s: no remote artifact of that id is installed", h.Dir, r.ID)
			}
			if err := gate(); err != nil {
				return nil, err
			}
			uid, _ := l.system().ids()
			n, err := closed(h, r.ID, uid)
			kept = append(kept, n...)
			if err != nil {
				return nil, err
			}
			var changes []Change
			if _, err := os.Stat(h.path("remote/pins/" + r.ID + "/cert.pem")); errors.Is(err, fs.ErrNotExist) {
				if changes, err = h.pairs(r.ID); err != nil {
					return nil, err
				}
				made, notes = true, append(notes, "a new credential was made for "+r.ID)
			}
			t, err := readTable(h)
			if err != nil {
				return nil, err
			}
			if !slices.ContainsFunc(t.Endpoints, func(x line) bool { return x.Name == r.ID }) {
				b, err := withLine(h, r.ID, unit.Name(r.ID)+":7443")
				if err != nil {
					return nil, err
				}
				changes, notes = append(changes, Change{Path: tableFile, Data: b}), append(notes, "the endpoint of "+r.ID+" was written again")
			}
			notes = append(notes, said...)
			if files != nil {
				changes, notes = append(changes, Change{Path: "remote/units/" + r.ID, Files: files}), append(notes, "the network allow-list of "+r.ID+" changed, and its unit was rendered again")
			}
			if len(changes) == 0 { // nothing to rename: the label is written here, under the lock
				return nil, label()
			}
			return changes, nil
		},
		Applied: func(*Done) error { return label() },
	})
	if err != nil {
		out.Change = def.Change{Written: done.Written, Notes: append(done.Notes, kept...)}
		return out, err
	}
	out.Change = def.Change{Written: done.Written, Notes: slices.Concat(done.Notes, kept, notes)}
	if made && running { // a stop that fails leaves the instance on the old key (decision 73)
		if _, err := l.Box.Unit(ctx, launch.UnitRequest{Home: h.Dir, ID: r.ID, Action: "stop"}); err != nil {
			return out, fmt.Errorf("the new credential of %s is kept, and its instance was not stopped: %w: the instance holds the old key until it restarts: run %q",
				r.ID, err, restartCommand(st.Target, r.ID))
		}
	}
	return l.run(ctx, r.Caller, h, in, out, made && running)
}

// run is the run phase of Start: Unit start, its refusal worded, the digest read back and
// held to the locked one, and the wait after an attach that left the no-network mode.
func (l Library) run(ctx context.Context, c def.Caller, h Home, in locked, out def.Started, restart bool) (def.Started, error) {
	ref := in.repo + "@" + in.image
	rep, err := l.Box.Unit(ctx, launch.UnitRequest{Home: h.Dir, ID: in.id, Action: "start"})
	var x *launch.UnitRefusal
	if errors.As(err, &x) {
		return out, worded(x, in.id, h.Dir, ref)
	}
	if err != nil {
		return out, err
	}
	s := rep.Started
	if s == nil {
		s = &launch.UnitStarted{Instance: "started", Kernel: "none"}
	}
	out.Outcome, out.Kernel = s.Instance, s.Kernel
	if restart {
		out.Outcome = "restarted"
	}
	if len(rep.Kernels) > 0 && s.Kernel != "none" {
		out.KernelContainer = rep.Kernels[0]
	}
	if s.FromNone && !podman(rep) {
		say(c, "waiting %d s after the first attach of the kernel container %s: its resolver reads the new network within that time", int(attachWait/time.Second), out.KernelContainer)
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-time.After(cmp.Or(l.attach, attachWait)):
		}
	}
	if s.Kernel == "none" && podman(rep) {
		n := kernelNetwork(h.Dir)
		say(c, "the kernel container of %s joins the network %s on Podman: make it with \"podman network create --internal %s\"", h.Dir, n, n)
	}
	st, err := l.Box.Unit(ctx, launch.UnitRequest{Home: h.Dir, ID: in.id, Action: "state"})
	if err != nil {
		return out, err
	}
	switch {
	case st.Container == nil:
		return out, refused("the container runtime reports no container of the unit of %s after its start", in.id)
	case st.Container.Digest != in.image && !slices.Contains(st.Container.Digests, ref):
		_, _ = l.Box.Unit(ctx, launch.UnitRequest{Home: h.Dir, ID: in.id, Action: "stop"})
		return out, refused("the running container of %s has the image %s, and the locked artifact pins %s: the instance that this run started was stopped", in.id, st.Container.Digest, in.image)
	}
	out.Image = ref
	return out, nil
}

// remoteIDs are the remote plugin ids whose unit files the home holds, sorted.
func remoteIDs(h Home) []string {
	dirs := h.glob("remote/units/*/*")
	var ids []string
	for _, d := range dirs {
		if id := filepath.Base(filepath.Dir(d)) + "/" + filepath.Base(d); trust.OKID(id) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// stopCommand is the stop of the unit of id on its target, as an operator runs it
// (ADR-061 decision 49).
func stopCommand(target, id string) string {
	if target == "systemd" {
		return "systemctl stop " + unit.Name(id)
	}
	return "docker stop " + unit.Name(id)
}

// restartCommand is the restart of the unit of id on its target, as an operator runs it
// (ADR-061 decision 73).
func restartCommand(target, id string) string {
	if target == "systemd" {
		return "systemctl restart " + unit.Name(id)
	}
	return "docker restart " + unit.Name(id)
}

// stopUnit stops the unit of the remote plugin id with no lock, once a change that
// revoked its credential is kept (ADR-061 decision 49; ADR-047 decision 37): Change.Unit
// says what it did, and a note on the systemd target says that root's copy stays
// enabled. It reports whether the unit is stopped or did not run; in a server process,
// whose toolbox carries no Unit, it notes that the command run on the host stops it, and for the
// plugin manager, manager, it answers not-stopped with that command (ADR-067 decision 5).
func (l Library) stopUnit(ctx context.Context, h Home, id string, manager bool, ch *def.Change) bool {
	if manager {
		ch.Unit = def.UnitDone{ID: id, Outcome: def.UnitNotStopped, Command: stopCommand("compose", id),
			Reason: "the kernel stops no process of a plugin; where systemd runs the unit, the command is " + stopCommand("systemd", id)}
		return false
	}
	ch.Unit = def.UnitDone{ID: id}
	st, err := l.Box.Unit(ctx, launch.UnitRequest{Home: h.Dir, ID: id, Action: "state"})
	if errors.Is(err, launch.ErrNotCarried) {
		ch.Unit = def.UnitDone{}
		ch.Notes = append(ch.Notes, fmt.Sprintf("the unit of %s is stopped only by the command run on the host", id))
		return false
	}
	ch.Unit.Target = cmp.Or(st.Target, "compose")
	if err == nil {
		_, err = l.Box.Unit(ctx, launch.UnitRequest{Home: h.Dir, ID: id, Action: "stop"})
	}
	if err != nil {
		ch.Unit.Outcome, ch.Unit.Reason, ch.Unit.Command = def.UnitNotStopped, err.Error(), stopCommand(ch.Unit.Target, id)
		return false
	}
	ch.Unit.Outcome = def.UnitNotRunning
	if ours(h, id, st) {
		ch.Unit.Outcome = def.UnitStopped
	}
	if ch.Unit.Target == "systemd" {
		ch.Notes = append(ch.Notes, fmt.Sprintf("the copy of %s.service that root installed stays enabled in the service manager", unit.Name(id)))
	}
	return true
}

// RenewKernel is plugin renew-kernel (ADR-061 decisions 70 and 73; ADR-041 decision 43).
// It reads the state of the unit of every installed remote plugin id, ending with
// nothing written on a host with no container runtime or on rootful Podman, and keeping
// another error of a read for the report of its id; under the lock it refuses a home
// with no remote/kernel/, checks the closed directories, makes a new pair of the kernel
// with the function of install, writes its certificate as kernel.pem into the directory
// of every instance, which it labels, and replaces remote/kernel/; then with no lock it
// stops each unit that ran and starts it again after the checks that Start makes before
// it starts anything, and reports each id: restarted, not-running, or not-restarted with
// the command to run, with ErrNotRestarted.
func (l Library) RenewKernel(ctx context.Context, r def.RenewKernelRequest) (def.Renewed, error) {
	h, err := l.home(r.Home, r.Trust)
	if err != nil {
		return def.Renewed{}, err
	}
	ids := remoteIDs(h)
	states, unread := map[string]launch.UnitReport{}, map[string]error{}
	for _, id := range ids {
		states[id], err = l.Box.Unit(ctx, launch.UnitRequest{Home: h.Dir, ID: id, Action: "state"})
		if errors.Is(err, launch.ErrNoRuntime) || errors.Is(err, launch.ErrNotCarried) {
			return def.Renewed{}, err
		}
		if err == nil && podman(states[id]) && !states[id].Runtime.Rootless {
			return def.Renewed{}, fmt.Errorf("%w: podman: rootful Podman runs no unit of remote code", launch.ErrNoRuntime)
		}
		unread[id] = err
	}
	var out def.Renewed
	var closedNotes, labelNotes []string
	var fingerprint string
	done, err := h.Write(ctx, Write{Command: "plugin renew-kernel",
		Plan: func() ([]Change, error) {
			if _, err := os.Stat(h.path("remote/kernel")); err != nil {
				return nil, refused("%s holds no kernel pair: no remote artifact is installed", h.Dir)
			}
			uid, _ := l.system().ids()
			var changes []Change
			key, cert, err := newKernelPair()
			if err != nil {
				return nil, err
			}
			for _, id := range remoteIDs(h) {
				n, err := closed(h, id, uid)
				closedNotes = append(closedNotes, n...)
				if err != nil {
					return nil, err
				}
				dir := h.path("remote/instances/" + id)
				files := map[string][]byte{"kernel.pem": cert}
				for _, f := range []string{"key.pem", "cert.pem"} {
					if files[f], err = os.ReadFile(filepath.Join(dir, f)); err != nil {
						return nil, err
					}
				}
				changes = append(changes, Change{Path: "remote/instances/" + id, Files: files, Instance: true})
			}
			fingerprint = derSum(cert)
			return append(changes, Change{Path: "remote/kernel", Files: map[string][]byte{"key.pem": key, "cert.pem": cert}}), nil
		},
		Applied: func(*Done) error {
			for _, id := range remoteIDs(h) {
				n, err := l.system().label(h.path("remote/instances/" + id))
				if err != nil {
					return err
				}
				labelNotes = append(labelNotes, n...)
			}
			return nil
		},
	})
	if err != nil {
		out.Change = def.Change{Written: done.Written, Notes: slices.Concat(done.Notes, closedNotes)}
		return out, err
	}
	out.Fingerprint = fingerprint
	notes := slices.Concat(closedNotes, []string{fmt.Sprintf("a new kernel pair was made for %s: %s", h.Dir, out.Fingerprint)}, labelNotes)
	out.Change = def.Change{Written: done.Written, Notes: slices.Concat(done.Notes, notes)}
	var failed []string
	for _, id := range ids {
		u := l.restart(ctx, r.Caller, h, id, states[id], unread[id])
		if u.Outcome == def.UnitNotRestarted {
			failed = append(failed, id)
		}
		out.Units = append(out.Units, u)
	}
	if len(failed) > 0 {
		return out, fmt.Errorf("%w: %s", def.ErrNotRestarted, strings.Join(failed, ", "))
	}
	return out, nil
}

// restart restarts the unit of id that ran on the new pair, as Start restarts one where
// it made a new pair (ADR-061 decision 70, step 3; decision 73); a unit whose state did
// not read, unread, is not-restarted with the restart to run.
func (l Library) restart(ctx context.Context, c def.Caller, h Home, id string, st launch.UnitReport, unread error) def.UnitDone {
	u := def.UnitDone{ID: id, Target: cmp.Or(st.Target, "compose")}
	again := restartCommand(u.Target, id)
	switch {
	case unread != nil:
		u.Outcome, u.Reason, u.Command = def.UnitNotRestarted, unread.Error(), again
		return u
	case !ours(h, id, st):
		u.Outcome = def.UnitNotRunning
		return u
	}
	// The container is stopped first, and the checks of Start then meet the stopped unit:
	// a refusal leaves it stopped until plugin start, which makes them again (decision 73).
	if _, err := l.Box.Unit(ctx, launch.UnitRequest{Home: h.Dir, ID: id, Action: "stop"}); err != nil {
		u.Outcome, u.Reason, u.Command = def.UnitNotRestarted, err.Error(), again
		return u
	}
	in, why := l.check5(ctx, h, id)
	if why == "" {
		var err error
		if in.egress, _, err = l.egressOf(ctx, h, id, in.pm, rowRef{}); err != nil {
			why = err.Error()
		} else {
			_, why = l.held(h, &in)
		}
	}
	if why != "" {
		u.Outcome, u.Reason, u.Command = def.UnitNotRestarted, why, "aiopsctl plugin start "+id
		return u
	}
	s, err := l.run(ctx, c, h, in, def.Started{ID: id}, true)
	if err != nil {
		u.Outcome, u.Reason, u.Command = def.UnitNotRestarted, strings.TrimPrefix(err.Error(), def.ErrRefused.Error()+": "), "aiopsctl plugin start "+id
		return u
	}
	u.Outcome, u.Image = def.UnitRestarted, s.Image
	return u
}
