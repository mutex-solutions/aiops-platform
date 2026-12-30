// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/oci"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/review"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/signing"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/submit"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// aiopsctl beside a process that runs the profile (ADR-067 decisions 2, 4, 5, 9 and 10): the plugin
// manager of the process writes the files and submits, and what only the host can do is done here,
// the credential of the site operator, the pull of an artifact and the stop of a unit.

// op is an operation that the manager is asked for.
type op struct {
	home, profile   string // of the request
	command, target string // reload.CommandEnable and the row, and so on
	remote          string // the id of the remote code that an install is of
	route           string
	body            wire.Request
	waits           [2]time.Duration
}

// managed has the manager of the process that runs the profile do o. asked is false where no
// process runs it, or the one that does takes no request within the connect window: nothing is done
// then, and the caller writes the files itself, with no word to the process.
func (l Library) managed(ctx context.Context, c def.Caller, o op) (ch def.Change, asked bool, err error) {
	h, err := l.home(o.home, c.Trust)
	if err == nil {
		o.profile, err = profileOf(h, o.profile)
	}
	if c.Reload != nil || err != nil || !submit.Running(h.Dir, o.profile) {
		return def.Change{}, false, nil // the caller finds the same error
	}
	key, err := h.siteKey()
	if err != nil {
		return def.Change{}, true, err
	}
	remote := o.remote // or the remote code whose unit the operation may leave with nobody to run it
	switch o.command {
	case reload.CommandDisable:
		_, remote = l.remoteRow(ctx, def.RowRequest{Caller: c, Home: h.Dir, Profile: o.profile, Row: o.target})
	case reload.CommandRemove:
		if remoteCode(h, o.target) {
			remote = o.target
		}
	}
	r, err := submit.Do(ctx, submit.Ask{Home: h.Dir, Profile: o.profile, Key: key, Route: o.route, Body: o.body, ConnectWait: o.waits[0], Wait: o.waits[1]})
	switch {
	case err != nil && !r.Lost:
		return def.Change{}, true, err
	case r.Kind == submit.NotRunning || r.Kind == submit.RestartRequired:
		return def.Change{}, false, nil
	case r.Kind == submit.Final && r.Last != nil:
		ch, err = r.Last.Ended()
	default:
		ch, err = ofReply(h, o, r, err)
	}
	ch, err = l.onHost(ctx, h, o, remote, ch, err)
	return ch, true, err
}

// ofReply is the change of an operation of which no last line came: what the process said of it by
// its id, or that nobody knows. end is the error of the context.
func ofReply(h Home, o op, r submit.Reply, end error) (def.Change, error) {
	var ch def.Change
	if r.Seen != nil { // what the manager had done before its own row restarted
		ch, _ = r.Seen.Ended()
		ch.Notes = slices.DeleteFunc(ch.Notes, func(n string) bool { return n == "" })
	}
	out := submit.Outcome{Kind: r.Kind, Result: r.Result, IDs: r.IDs, Last: r.Status, Sent: true}
	res := submit.Record(h.Dir, o.profile, o.command, o.target, out, errors.Join(end, because(r.Why, r.Result == nil)), &ch, nil, describe)
	if out.Restore() {
		ch.Written = nil
		ch.Notes = append(ch.Notes, "the process restored the home from its snapshot")
	}
	return ch, res
}

// because is the reason why, as an error, where it is one of an unknown end.
func because(why string, unknown bool) error {
	if why == "" || !unknown {
		return nil
	}
	return errors.New(why)
}

// onHost does what the manager leaves to aiopsctl: it stops the unit of the remote code whose
// credential the operation revoked, and once a removed artifact has no unit any more it removes the
// files of that unit (ADR-067 decision 5). The directory of an instance that was installed gets its
// label here, since root may enable the unit before anybody runs plugin start (ADR-047 decision 56).
func (l Library) onHost(ctx context.Context, h Home, o op, remote string, ch def.Change, err error) (def.Change, error) {
	if o.command == reload.CommandInstall {
		if err != nil || remote == "" {
			return ch, err
		}
		notes, err := l.system().label(h.path("remote/instances/" + remote))
		if err != nil {
			err = fmt.Errorf("%s is installed, and its instance cannot read its credential: %w", remote, err)
		}
		ch.Notes = append(ch.Notes, notes...)
		return ch, err
	}
	id := ch.Unit.ID
	if id == "" && remote != "" && ch.Result != nil && def.Shows(ch.Result, o.command, o.target) {
		// The line that named the unit was lost. The pin went with the change where the unit is to stop.
		if _, serr := os.Stat(h.path("remote/pins/" + remote)); errors.Is(serr, fs.ErrNotExist) {
			id, ch.Unit.Outcome = remote, def.UnitNotStopped
		}
	}
	if id == "" || ch.Unit.Outcome != def.UnitNotStopped {
		return ch, err
	}
	var res error // the error but for the unit that was not stopped
	if errors.Is(err, def.ErrSubmission) {
		text, _, _ := strings.Cut(err.Error(), "\n"+notStopped("").Error())
		res = pluginmanager.Err(wire.NewError(text, wire.CauseSubmission))
	}
	kept := fmt.Sprintf("the row %s is disabled and the credential of %s is revoked", o.target, id)
	if o.command == reload.CommandRemove {
		kept = fmt.Sprintf("%s is removed from %s and its credential is revoked", id, o.profile)
		stays := unitStays(id)
		ch.Notes = slices.DeleteFunc(ch.Notes, func(n string) bool { return n == stays })
	}
	res = l.unitAfter(ctx, h, id, true, false, false, &ch, res, kept)
	_, kerr := os.Stat(h.path("bundles/" + id))
	if o.command == reload.CommandRemove {
		written, notes := l.unitGone(ctx, h, id, errors.Is(kerr, fs.ErrNotExist), ch.Unit)
		ch.Written, ch.Notes = append(ch.Written, written...), append(ch.Notes, notes...)
	}
	return ch, res
}

// siteKey returns the private key of the site operator, which the first command that needs one
// makes with its public key in operator/ of the home. To remove the directory is to rotate the pair.
func (h Home) siteKey() ([]byte, error) {
	if err := h.owned(); err != nil {
		return nil, err
	}
	dir := h.path(wire.OperatorDir)
	key, err := h.readSiteKey()
	if !errors.Is(err, fs.ErrNotExist) {
		return key, err
	}
	h.step("no key")
	turn, err := flocked(h.Dir, os.O_RDONLY, syscall.LOCK_EX) // one command at a time makes a pair, or repairs one
	if err != nil {
		return nil, err
	}
	defer turn.Close()
	if key, err = h.readSiteKey(); !errors.Is(err, fs.ErrNotExist) { // another command was first, whose pair counts
		return key, err
	}
	if _, err := os.Stat(dir); err == nil { // half a pair, as somebody left it
		if err := os.RemoveAll(dir); err != nil {
			return nil, err
		}
	}
	private, public, err := wire.NewSiteKey()
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(h.Dir, "."+wire.OperatorDir+"-") // of mode 0700
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	if err := errors.Join(writeFile(filepath.Join(tmp, wire.SiteKeyFile), private), writeFile(filepath.Join(tmp, wire.SitePubFile), public), syncDir(tmp)); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, dir); err != nil {
		return nil, err
	}
	return private, syncDir(h.Dir)
}

// readSiteKey reads the private key, and refuses one that anybody else can read. The error is
// fs.ErrNotExist where a file of the pair is missing.
func (h Home) readSiteKey() ([]byte, error) {
	p := h.path(wire.OperatorDir + "/" + wire.SiteKeyFile)
	_, err := os.Stat(h.path(wire.OperatorDir + "/" + wire.SitePubFile))
	st, serr := os.Stat(p)
	if err := cmp.Or(err, serr); err != nil {
		return nil, err
	}
	if st.Mode().Perm()&0o077 != 0 {
		return nil, refused("%s has mode %#o, and only the site user may read it: remove %s, and the next command makes a new pair", p, st.Mode().Perm(), filepath.Dir(p))
	}
	return os.ReadFile(p)
}

// left is an artifact that aiopsctl put under incoming/ of the home for the manager.
type left struct {
	digest string
	remote string // the id of remote code, "" for any other artifact
	done   func() // removes it, unless another command has the same one there
}

// leave pulls the artifact of the spec with the credentials of the caller, verifies it as install
// does, and writes it with its referrers as an OCI layout into incoming/sha256-<hex>/ of the home
// (ADR-067 decision 4). No credential reaches the manager, which verifies the layout again. What an
// earlier command left that ended early is removed.
func (l Library) leave(ctx context.Context, h Home, r def.InstallRequest, via def.Found, keepIndex func() error) (in left, err error) {
	ctx, ended := l.bounded(ctx)
	defer func() { err = ended(err) }()
	src, d, err := open(ctx, r.Caller, via.Spec)
	err = cmp.Or(err, review.HoldDigest(r.Digest, d.Digest.String()))
	if err != nil {
		return left{}, err
	}
	a, err := verified(ctx, h, src, d, l.releaseSigner(ctx)...)
	if err == nil {
		err = l.installStops(ctx, h, r.Caller, via, d.Digest.String(), &a, nil)
	}
	if err == nil {
		err = fromRegistry(a, via.Spec)
	}
	if err == nil && keepIndex != nil {
		err = keepIndex()
	}
	if err != nil {
		return left{}, err
	}
	dir := h.path("incoming")
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return left{}, err
	}
	turn, err := flocked(filepath.Join(dir, ".lock"), os.O_RDWR|os.O_CREATE, syscall.LOCK_EX)
	if err != nil {
		return left{}, err
	}
	defer turn.Close()
	es, err := os.ReadDir(dir)
	for _, e := range es {
		if e.IsDir() { // one that a command uses holds its lock
			drop(filepath.Join(dir, e.Name()))
		}
	}
	tmp, terr := os.MkdirTemp(dir, ".new-")
	if err := errors.Join(err, terr); err != nil {
		return left{}, err
	}
	dst := filepath.Join(dir, "sha256-"+d.Digest.Encoded())
	if _, serr := os.Stat(dst); serr == nil { // another command has it there now
		_ = os.RemoveAll(tmp)
	} else if err = layoutOf(ctx, src, d, a, tmp); err == nil {
		err = os.Rename(tmp, dst)
	}
	var use *os.File
	if err == nil {
		use, err = flocked(dst, os.O_RDONLY, syscall.LOCK_SH)
	}
	if err != nil {
		_ = os.RemoveAll(tmp)
		return left{}, err
	}
	if slices.Contains(a.Runtimes, "remote") {
		in.remote = a.ID
	}
	return left{digest: d.Digest.String(), remote: in.remote, done: func() {
		turn, err := flocked(filepath.Join(dir, ".lock"), os.O_RDWR, syscall.LOCK_EX)
		_ = use.Close()
		if err == nil {
			drop(dst)
			_ = turn.Close()
		}
	}}, nil
}

// flocked opens p and takes its flock(2), which ends with the file.
func flocked(p string, flag, how int) (*os.File, error) {
	f, err := os.OpenFile(p, flag, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), how); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// drop removes the directory p of incoming/ unless a command uses it.
func drop(p string) {
	if f, err := flocked(p, os.O_RDONLY, syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
		_ = os.RemoveAll(p)
		_ = f.Close()
	}
}

// layoutOf is copyArtifact into the layout dir.
func layoutOf(ctx context.Context, src source, d ocispec.Descriptor, a trusted, dir string) error {
	s, err := oci.NewWithContext(ctx, dir)
	if err == nil {
		err = copyArtifact(ctx, src, d, a, s)
	}
	if err == nil {
		err = s.Tag(ctx, d, "incoming")
	}
	return err
}

// copyArtifact writes the artifact a at d of src, with what install reads of its referrers, into s.
// Each part is read under the bounds of install.
func copyArtifact(ctx context.Context, src source, d ocispec.Descriptor, a trusted, s content.Pusher) error {
	put := func(d ocispec.Descriptor, raw []byte, m ocispec.Manifest) error {
		for _, l := range append([]ocispec.Descriptor{m.Config}, m.Layers...) {
			b, err := fetch(ctx, src, l)
			if err == nil {
				err = pushBlob(ctx, s, l, b)
			}
			if err != nil {
				return err
			}
		}
		return pushBlob(ctx, s, d, raw)
	}
	if err := put(d, a.raw, a.m); err != nil {
		return err
	}
	for _, of := range []string{signing.BundleType, signing.StatementType} {
		rs, err := referrers(ctx, src, d, of)
		if err != nil {
			return err
		}
		for _, r := range rs {
			raw, err := fetch(ctx, src, r.desc)
			if err == nil {
				err = put(r.desc, raw, r.Manifest)
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}
