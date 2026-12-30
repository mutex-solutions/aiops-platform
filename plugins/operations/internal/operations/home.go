// SPDX-License-Identifier: Apache-2.0

// Package operations is the operations library of the plugin aiops/operations
// (ADR-061 decisions 14 to 19; ADR-060 decision 41). In aiopsctl it asks the plugin manager of the
// process that runs the profile, and in that process it works for the manager (ADR-067 decision 2).
package operations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// Home is one $AIOPS_HOME as the library writes it.
type Home struct {
	Dir       string             // the absolute path of the home
	LockWait  time.Duration      // how long a second writer waits for write.lock
	trustFile string             // the operator's explicit trust file; empty reads the home's
	hook      func(stage string) // a test's view of the steps of a write
	euid      func() int         // the effective user; os.Geteuid when nil
}

// Change is one path that a write replaces, creates or removes: a file with Data, a
// directory written whole with Files, or with Remove a path removed.
type Change struct {
	Path     string            // the slash path under the home
	Data     []byte            // the content of a file
	Files    map[string][]byte // the files of a directory, by name
	Remove   bool              // the path is removed
	Instance bool              // Files is the directory of an instance (ADR-047 decision 43)
}

// Write is one write of the home.
type Write struct {
	Command string                          // the holder's command, recorded in write.lock
	Plan    func() ([]Change, error)        // reads the home under the lock: the changes, in rename order; none writes and submits nothing
	Applied func(*Done) error               // runs once the renames are done, before the submission; an error restores
	Submit  func(ctx context.Context) error // the submission once the renames are done; an error restores, but a pending one
	After   func(*Done)                     // runs under the lock once the write is kept and no restore undoes it
	Stage   func(string)                    // hears written and restored under the lock
}

func stageOf(c def.Caller) func(string) {
	if c.Reload != nil {
		return c.Stage
	}
	return nil
}

// pending is the error of a submission that the queue of this process took and whose end the write
// did not hear: the files stay, and so does their snapshot, for Library.Settle.
type pending reload.ID

func (p pending) Error() string {
	return fmt.Sprintf("operation %d is not final yet", reload.ID(p))
}

// Done is what a write did.
type Done struct {
	Written []string // the absolute paths written, in rename order
	Notes   []string // what the operator is told
}

// The refusals of a write, which match the errors of the definition.
var (
	ErrLocked = fmt.Errorf("%w", def.ErrLocked)
	ErrOwner  = fmt.Errorf("%w: the home is owned by another user", def.ErrRefused)
)

const (
	lockFile     = "write.lock"
	snapshotDir  = "snapshot"                  // which a container mounts, so nothing renames it (ADR-047 decision 13)
	snapshotList = snapshotDir + "/paths.json" // written last and removed first: a snapshot is one while it has its list
	snapshotSent = snapshotDir + "/submitted"  // the mark: the write's submission may have reached the row
	// What the mark says once that is decided. Until then it is empty, or holds the id of a pending
	// operation, and the next writer keeps the files as those of an unknown verdict.
	markKept    = "kept"    // the write stands, and only its snapshot is left to remove
	markRefused = "refused" // the snapshot is to be restored
	// restoreBound is how long a restore runs after its write failed or its context
	// ended: half the drain deadline of ADR-059 decision 30 (ADR-061 decision 17).
	restoreBound = 5 * time.Second
	lockPoll     = 20 * time.Millisecond
)

// Write runs one write of the home (ADR-061 decisions 17 and 19). It makes sure of
// the home, takes write.lock, restores a snapshot that an interrupted write left,
// runs the plan, writes into snapshot/ a copy of each path the plan replaces and the
// list of those it creates, renames each change into place, submits, removes the
// snapshot, and then runs After. A failure after the snapshot, a failed submission and the end of ctx
// restore the snapshot under a context of their own, bounded to five seconds, unless unmark fails; when
// the bound passes or the process dies, the snapshot stays for the next writer, which
// restores what is left of it under its own context before anything else, but drops
// one whose write died while its submission was out. A snapshot that cannot be removed whole fails
// the write only while the next writer would restore it.
func (h Home) Write(ctx context.Context, w Write) (Done, error) {
	narrowed, err := h.prepare()
	if err != nil {
		return Done{}, err
	}
	unlock, err := h.lock(ctx, w.Command)
	if err != nil {
		return Done{}, err
	}
	defer unlock()
	var done Done
	note, err := h.recover(ctx)
	if err != nil {
		return done, fmt.Errorf("restore the snapshot of an interrupted write in %s: %w", h.path(snapshotDir), err)
	}
	done.Notes = slices.DeleteFunc([]string{narrowed, note}, func(n string) bool { return n == "" })
	if err := ctx.Err(); err != nil {
		return done, err
	}
	changes, err := w.Plan()
	if p := pending(0); errors.As(err, &p) { // the plan has nothing to write, and submitted
		return done, nil
	}
	if err != nil || len(changes) == 0 {
		return done, err
	}
	if err := h.snapshot(changes); err != nil {
		return done, errors.Join(err, h.drop())
	}
	kept := slices.Clone(done.Notes) // what the write kept, before Applied adds its notes
	err = h.apply(ctx, changes, &done)
	if err == nil && w.Stage != nil {
		w.Stage(def.StageWritten)
	}
	if err == nil && w.Applied != nil {
		err = w.Applied(&done)
	}
	if err == nil {
		err = ctx.Err()
	}
	sent, marked := h.path(snapshotSent), false
	if err == nil && w.Submit != nil {
		// From here the row may take the change, so a write killed before it decides keeps
		// its files (ADR-062 decision 11).
		err = errors.Join(writeFile(sent, nil), syncDir(h.path(snapshotDir)))
		var none *fs.PathError
		marked = !errors.As(err, &none) || none.Op != "open" || none.Path != sent
		if err == nil {
			err = w.Submit(ctx)
		}
	}
	if p := pending(0); errors.As(err, &p) {
		return done, errors.Join(writeFile(sent, fmt.Appendf(nil, "%d", p)), syncDir(h.path(snapshotDir)))
	}
	var stays []string
	if err == nil {
		stays, err = h.over(w.Submit != nil)
	}
	if err != nil {
		if marked { // or there is no mark, whatever a look at snapshot/ says
			if merr := h.unmark(); merr != nil {
				return done, fmt.Errorf("%w; %v", err, merr)
			}
		}
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), restoreBound)
		defer cancel()
		stays, rerr := h.restore(rctx)
		if rerr != nil {
			return Done{}, fmt.Errorf("%w; the restore stopped, and the next writer restores %s: %v", err, h.path(snapshotDir), rerr)
		}
		if w.Stage != nil {
			w.Stage(def.StageRestored)
		}
		return Done{Notes: slices.Concat(kept, []string{"restored the home from its snapshot"}, stays)}, err
	}
	done.Notes = append(done.Notes, stays...)
	if w.After != nil {
		w.After(&done)
	}
	return done, nil
}

// replace puts data at the path rel, one file that one rename replaces, once fresh says so under
// write.lock. It returns what the operator is told. A snapshot that is there stays as it is: that of an
// operation whose verdict is out, and one that the next Write restores.
func (h Home) replace(ctx context.Context, command, rel string, data []byte, fresh func() (bool, error)) (string, error) {
	note, err := h.prepare()
	if err != nil {
		return "", err
	}
	unlock, err := h.lock(ctx, command)
	if err != nil {
		return note, err
	}
	defer unlock()
	if ok, err := fresh(); err != nil || !ok {
		return note, err
	}
	return note, h.apply(ctx, []Change{{Path: rel, Data: data}}, &Done{})
}

// over drops the snapshot of a write that is over. Where a part of it stays that no writer restores,
// since its list is gone or its submission is out, sent, the write ends as it did and the operator is
// told, also that a home whose list stays starts no server (boot.Run).
func (h Home) over(sent bool) (notes []string, err error) {
	if err = h.drop(); err == nil {
		return nil, nil
	}
	if _, lerr := os.Lstat(h.path(snapshotList)); errors.Is(lerr, fs.ErrNotExist) {
		return []string{fmt.Sprintf("%s is not empty, and the next write has to empty it first: %v", h.path(snapshotDir), err)}, nil
	}
	if !sent {
		return nil, err
	}
	_ = writeFile(h.path(snapshotSent), []byte(markKept)) // where it cannot say so, the next writer keeps the files as well
	return []string{fmt.Sprintf("the change is made, but no server starts on this home until a write, such as aiopsctl profile sanitize <profile>, has emptied %s: %v",
		h.path(snapshotDir), err)}, nil
}

// unmark has the next writer finish the restore of a write that submitted, should it stop. The mark
// says so in place, which a directory that takes no change still allows, or goes. Where neither can be,
// the next writer keeps the files, so no restore may begin: it could leave a part of the change.
func (h Home) unmark() error {
	sent := h.path(snapshotSent)
	if _, err := os.Lstat(sent); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	err := writeFile(sent, []byte(markRefused))
	if err == nil || os.Remove(sent) == nil {
		return nil
	}
	l, lerr := h.list()
	names := strings.Join(slices.Concat(l.Replaced, l.Created), ", ")
	if lerr != nil {
		names = "those that " + h.path(snapshotList) + " lists"
	}
	return fmt.Errorf("the files of the write stay, and the next write keeps them, since its mark cannot be changed: %s: %w", names, errors.Join(err, lerr))
}

// drop removes the snapshot: its list first, so a kill while its files are removed leaves nothing
// that the next writer takes for one. The directory stays, empty, since a container may mount it.
func (h Home) drop() error {
	dir := h.path(snapshotDir)
	es, err := os.ReadDir(dir)
	if len(es) == 0 {
		return err
	}
	if err == nil {
		err = os.RemoveAll(h.path(snapshotList))
	}
	if err == nil {
		err = syncDir(dir)
	}
	if err != nil {
		return err
	}
	h.step("trashed")
	for _, e := range es {
		err = errors.Join(err, os.RemoveAll(filepath.Join(dir, e.Name())))
	}
	return err
}

func (h Home) path(rel string) string { return filepath.Join(h.Dir, filepath.FromSlash(rel)) }

// glob returns the paths under h.Dir that the slash pattern rel names, as h.path makes
// them. It matches rel against os.DirFS(h.Dir), so a metacharacter in h.Dir is literal
// and never expands to another home (§4 (cc); ADR-047; ADR-061 decision 49; ADR-063
// decision 68).
func (h Home) glob(rel string) []string {
	matches, _ := fs.Glob(os.DirFS(h.Dir), rel)
	for i, m := range matches {
		matches[i] = h.path(m)
	}
	return matches
}

func (h Home) step(stage string) {
	if h.hook != nil {
		h.hook(stage)
	}
}

// prepare creates the home, run/ and the directories of def.Mounts with mode 0700 where they are missing, but not a
// missing parent, and refuses a home whose owner is not the effective user (ADR-047
// decision 14); it sets a run/ of another mode to 0700, and returns what it says of it.
func (h Home) prepare() (string, error) {
	if err := os.Mkdir(h.Dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	if err := h.owned(); err != nil {
		return "", err
	}
	// A container mounts each of these apart, so each is there from the first write and stays.
	for _, dir := range append([]string{"run"}, def.Mounts...) {
		if err := os.Mkdir(h.path(dir), 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return "", err
		}
	}
	// The S1 server created run/ with mode 0755, and what it holds of the listener is for the site user.
	if st, err := os.Stat(h.path("run")); err != nil || st.Mode().Perm() == 0o700 {
		return "", err
	} else if err := os.Chmod(h.path("run"), 0o700); err != nil {
		return "", err
	}
	return "set " + h.path("run") + " to mode 0700, since only the site user enters it (ADR-047 decision 14)", nil
}

// owned refuses a home whose owner is not the effective user (ADR-047 decision 14), and one
// that is no directory.
func (h Home) owned() error {
	st, err := os.Stat(h.Dir)
	if err != nil {
		return err
	}
	euid := os.Geteuid()
	if h.euid != nil {
		euid = h.euid()
	}
	if s, ok := st.Sys().(*syscall.Stat_t); ok && int(s.Uid) != euid {
		return fmt.Errorf("%w: %s belongs to uid %d, and this process runs as uid %d (ADR-047 decision 14)", ErrOwner, h.Dir, s.Uid, euid)
	}
	if !st.IsDir() {
		return fmt.Errorf("the home %s is not a directory", h.Dir)
	}
	return nil
}

// lock takes the exclusive flock(2) of write.lock, the one file of the home that is
// created once with mode 0600 and never renamed or deleted, since the lock binds to one
// inode (ADR-061 decision 19). The system releases it when its holder exits. A second
// writer tries until LockWait has passed and then fails, naming the holder from the
// record that it reads without the lock. The holder writes its record, its process id
// and its command, in place through the locked descriptor.
func (h Home) lock(ctx context.Context, command string) (func(), error) {
	p := h.path(lockFile)
	f, err := os.OpenFile(p, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	fd := int(f.Fd())
	deadline := time.Now().Add(h.LockWait)
	tick := time.NewTicker(lockPoll)
	defer tick.Stop()
	for {
		err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errors.Join(err, f.Close())
		}
		if !time.Now().Before(deadline) {
			return nil, errors.Join(fmt.Errorf("%w: %s, after %v, by %s (ADR-061 decision 19)", ErrLocked, p, h.LockWait, holder(p)), f.Close())
		}
		select {
		case <-ctx.Done():
			return nil, errors.Join(ctx.Err(), f.Close())
		case <-tick.C:
		}
	}
	unlock := func() { _ = syscall.Flock(fd, syscall.LOCK_UN); _ = f.Close() }
	err = f.Truncate(0)
	if err == nil {
		_, err = f.WriteAt(fmt.Appendf(nil, "%d %s\n", os.Getpid(), command), 0)
	}
	if err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// holder reads the record of write.lock at p: a short or empty read is an unknown
// holder.
func holder(p string) string {
	b, _ := os.ReadFile(p)
	s, whole := strings.CutSuffix(string(b), "\n")
	pid, cmd, ok := strings.Cut(s, " ")
	if !whole || !ok || pid == "" {
		return "an unknown holder"
	}
	return "process " + pid + " (" + cmd + ")"
}

// paths is the list of a snapshot: the paths a write replaces, whose copies are under
// files/, and the paths it creates.
type paths struct{ Replaced, Created []string }

// snapshot writes into snapshot/ a copy of each path that changes replace and then the list
// of them and of the paths they create, the highest missing directory for a path whose parent is
// missing.
func (h Home) snapshot(changes []Change) error {
	if err := h.drop(); err != nil {
		return err
	}
	dir := h.path(snapshotDir)
	var l paths
	for _, c := range changes {
		_, err := os.Lstat(h.path(c.Path))
		switch {
		case err == nil:
			l.Replaced = append(l.Replaced, c.Path)
			if err := copyTree(h.path(c.Path), filepath.Join(dir, "files", filepath.FromSlash(c.Path))); err != nil {
				return err
			}
		case !errors.Is(err, fs.ErrNotExist):
			return err
		default:
			top := c.Path
			for d := path.Dir(c.Path); d != "."; d = path.Dir(d) {
				if _, err := os.Lstat(h.path(d)); err == nil {
					break
				}
				top = d
			}
			if !slices.ContainsFunc(l.Created, func(p string) bool { return p == top || strings.HasPrefix(top, p+"/") }) {
				l.Created = append(l.Created, top)
			}
		}
	}
	err := progress(dir, l)
	if err == nil {
		err = syncDir(h.Dir)
	}
	return err
}

// apply renames each change into place, in order: a file or a directory is written
// beside its target and renamed over it. The directory of an instance is of mode 0755
// with files of mode 0644, and the home and each directory above it are set to 0700,
// its guard on the host (ADR-047 decision 43).
func (h Home) apply(ctx context.Context, changes []Change, done *Done) error {
	for _, c := range changes {
		if err := ctx.Err(); err != nil {
			return err
		}
		dst := h.path(c.Path)
		dir := filepath.Dir(dst)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		for d := c.Path; c.Instance && d != "."; {
			d = path.Dir(d)
			if st, err := os.Stat(h.path(d)); err != nil {
				return err
			} else if st.Mode().Perm() == 0o700 { // a container mounts the home itself read-only
				continue
			}
			if err := os.Chmod(h.path(d), 0o700); err != nil {
				return err
			}
		}
		tmp := filepath.Join(dir, "."+filepath.Base(dst)+".new")
		err := os.RemoveAll(tmp)
		if c.Remove {
			err = errors.Join(err, os.RemoveAll(dst))
		} else if err == nil && c.Files != nil {
			err = writeDir(tmp, c.Files, c.Instance)
			if err == nil {
				err = os.RemoveAll(dst)
			}
		} else if err == nil {
			err = writeFile(tmp, c.Data)
		}
		if err == nil && !c.Remove {
			err = os.Rename(tmp, dst)
		}
		if err == nil {
			err = syncDir(dir)
		}
		if err != nil {
			return err
		}
		done.Written = append(done.Written, dst)
		h.step("renamed")
	}
	return nil
}

// recover empties a snapshot/ with no list, which is part of one that was being written, since no
// change was renamed before it was whole, or removed, and restores a whole one. One whose write
// ended while its submission might reach the row is dropped, not restored: the process may run the
// change (ADR-062 decision 11). It returns what the operator is told. The restore is
// not bounded: the writer holds the lock and does nothing else until it is done, and
// ctx stops it with its progress kept.
func (h Home) recover(ctx context.Context) (string, error) {
	if _, err := os.Stat(h.path(snapshotList)); errors.Is(err, fs.ErrNotExist) {
		return "", h.drop()
	} else if err != nil {
		return "", err
	}
	switch b, err := os.ReadFile(h.path(snapshotSent)); {
	case errors.Is(err, fs.ErrNotExist) || string(b) == markRefused:
	case string(b) == markKept:
		return "", h.drop()
	default:
		return "kept the files of an interrupted write whose submission may have reached the running process, and dropped its snapshot: the verdict of that submission is unknown (ADR-062 decision 11); profile render shows the files", h.drop()
	}
	stays, err := h.restore(ctx)
	return strings.Join(append([]string{"restored the snapshot that an interrupted write left in " + h.path(snapshotDir)}, stays...), "; "), err
}

// restore copies each replaced path back from the snapshot, removes each created path
// and then the snapshot. After each entry it writes paths.json without that entry, and
// each step can run again, so a restore that stopped is finished by the next one from
// where it stopped. The notes are those of over.
func (h Home) restore(ctx context.Context) (notes []string, err error) {
	snap := h.path(snapshotDir)
	l, err := h.list()
	if err != nil {
		return nil, err
	}
	for len(l.Replaced) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rel := l.Replaced[0]
		dst := h.path(rel)
		tmp := filepath.Join(filepath.Dir(dst), "."+filepath.Base(dst)+".restore")
		err := os.RemoveAll(tmp)
		if err == nil {
			err = copyTree(filepath.Join(snap, "files", filepath.FromSlash(rel)), tmp)
		}
		if st, serr := os.Stat(tmp); err == nil && serr == nil && st.IsDir() {
			err = os.RemoveAll(dst)
		}
		if err == nil {
			err = os.Rename(tmp, dst)
		}
		if err == nil {
			l.Replaced = l.Replaced[1:]
			err = progress(snap, l)
		}
		if err != nil {
			return nil, err
		}
		h.step("restored")
	}
	for len(l.Created) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		err := os.RemoveAll(h.path(l.Created[0]))
		if err == nil {
			l.Created = l.Created[1:]
			err = progress(snap, l)
		}
		if err != nil {
			return nil, err
		}
		h.step("restored")
	}
	return h.over(false)
}

// list reads the list of the snapshot.
func (h Home) list() (l paths, err error) {
	b, err := os.ReadFile(h.path(snapshotList))
	if err == nil {
		err = json.Unmarshal(b, &l)
	}
	for _, rel := range slices.Concat(l.Replaced, l.Created) {
		if err == nil && (!fs.ValidPath(rel) || rel == ".") {
			err = fmt.Errorf("the snapshot names %q, which is not a path under the home", rel)
		}
	}
	return l, err
}

// progress replaces paths.json of the snapshot snap with l, the entries a restore has
// left to restore.
func progress(snap string, l paths) error {
	b, err := json.Marshal(l)
	if err == nil {
		err = writeFile(filepath.Join(snap, "paths.json.new"), b)
	}
	if err == nil {
		err = os.Rename(filepath.Join(snap, "paths.json.new"), filepath.Join(snap, "paths.json"))
	}
	if err == nil {
		err = syncDir(snap)
	}
	return err
}

// copyTree copies the file or the directory src to dst with the modes of what it
// copies, a file at least 0600 and a directory at least 0700, so that a restore gives
// the directory of an instance back as a unit reads it (ADR-047 decision 43).
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		st, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return errors.Join(os.MkdirAll(target, 0o700), os.Chmod(target, st.Mode().Perm()|0o700))
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", p)
		}
		b, err := os.ReadFile(p)
		if err == nil {
			err = os.MkdirAll(filepath.Dir(target), 0o700)
		}
		if err == nil {
			err = writeFile(target, b)
		}
		if err == nil {
			err = os.Chmod(target, st.Mode().Perm()|0o600)
		}
		return err
	})
}

// writeDir writes files into the new directory dir: the directory of an instance with
// mode 0755 and its files 0644 (ADR-047 decision 43), any other with 0700 and 0600.
func writeDir(dir string, files map[string][]byte, instance bool) error {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	for name, data := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if !filepath.IsLocal(filepath.FromSlash(name)) {
			return fmt.Errorf("%q is not a path under the directory", name)
		}
		err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), writeFile(p, data))
		if err == nil && instance {
			err = os.Chmod(p, 0o644)
		}
		if err != nil {
			return err
		}
	}
	if instance {
		if err := os.Chmod(dir, 0o755); err != nil {
			return err
		}
	}
	return syncDir(dir)
}

// writeFile writes data to p with mode 0600 and syncs it.
func writeFile(p string, data []byte) error {
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
