// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// The plugins of a profile: what install, enable, disable and remove change, on the
// verdict, the Rendered and the Result of the config.

// layer is what the fake holds of one profile of a home.
type layer struct {
	bundles []string
	enabled map[string]bool
	locked  []operations.Locked
}

// rowResult says what row did: whether the change was kept, whether it wrote a
// departure of the row, and whether an enabled row of another profile or of the
// changed profile still names the plugin.
type rowResult struct {
	kept, wrote, left bool
}

func (s served) Gate(_ context.Context, r operations.GateRequest) (launch.Verdict, error) {
	return do(s, "Gate", func() (launch.Verdict, error) {
		if !filepath.IsAbs(r.Against) {
			return launch.Verdict{}, usage("the signed manifest %q is not an absolute path", r.Against)
		}
		if err := layoutSpec(r.Spec); err != nil {
			return launch.Verdict{}, err
		}
		_, err := s.f.artifactAt(r.Spec)
		return s.f.cfg.Verdict, err
	})
}

func (s served) Install(ctx context.Context, r operations.InstallRequest) (operations.Change, error) {
	return do(s, "Install", func() (operations.Change, error) {
		ch := operations.Change{Verdict: s.f.cfg.Verdict}
		if r.Incoming != "" { // what it packed stands for what aiopsctl left there
			r.Spec = s.f.byDigest(r.Incoming)
		}
		a, signer, via, err := s.f.signer(ctx, operations.SpecRequest{Caller: r.Caller, Home: r.Home, Spec: r.Spec, Index: r.Index})
		if err == nil {
			err = operations.ProfileName(r.Profile)
		}
		for _, c := range ch.Verdict.Clauses {
			if c.Outcome == launch.OutcomeDeny && err == nil {
				err = refused("check %d denies: %s", c.Check, c.Reason)
			}
		}
		switch {
		case err != nil:
			return ch, err
		case ch.Verdict.RebuildRequired:
			ch.DistLines = []string{"plugins:", fmt.Sprintf("  - {module: %s, version: %s, sum: %s}", a.module[0], a.module[1], a.module[2])}
			return ch, operations.ErrRebuildRequired
		case r.Profile == "cli" && !slices.Contains(a.in.Runtimes, "inproc"):
			return ch, refused("into the profile cli only in-process code installs (ADR-061 decision 40)")
		}
		ch.Artifact = operations.Locked{ID: a.in.ID, Digest: a.in.Digest}
		ch, _, err = s.f.change(ctx, r.Caller, r.Home, r.Profile, reload.CommandInstall, a.in.ID, &ch, func(l *layer, st *state) error {
			held, kept := st.holders(r.Profile, a.in.ID), st.kept[a.in.ID]
			clash := slices.IndexFunc(l.bundles, func(b string) bool { return operations.Group(b) == operations.Group(a.in.ID) })
			switch {
			case len(held) > 0 && kept != a.in.Digest:
				return refused("the profiles %s name %s at %s, and a site holds one digest of a plugin id (ADR-047 decision 7)",
					strings.Join(held, ", "), a.in.ID, cmp.Or(kept, "no kept files"))
			case clash >= 0:
				return refused("%s holds %s, an artifact of the name %s (ADR-047 decision 17)", r.Profile, l.bundles[clash], operations.Group(a.in.ID))
			case kept != "" && len(held) == 0:
				ch.Notes = append(ch.Notes, "removed the leftover bundles/"+a.in.ID+", which no profile names (ADR-047 decision 10)")
			}
			if via.RenamedFrom != "" {
				ch.Notes = append(ch.Notes, via.RenamedFrom+" was renamed to "+via.ID)
			}
			st.kept[a.in.ID], l.bundles = a.in.Digest, append(l.bundles, a.in.ID)
			if !slices.Contains(a.in.Runtimes, "inproc") {
				l.locked = append(l.locked, operations.Locked{ID: a.in.ID, Digest: a.in.Digest})
			}
			st.records = append(slices.DeleteFunc(st.records, func(x operations.Record) bool { return x.Digest == a.in.Digest }),
				operations.Record{Digest: a.in.Digest, Kind: "artifact", Signer: signer, ID: a.in.ID, Index: via.Index})
			return nil
		})
		return ch, err
	})
}

// holders returns the profiles of the home but p whose bundle list names id. Each holds
// the digest of the kept files, its lock entry's for a pack, since an install of
// another digest is refused while one does (ADR-047 decisions 7 and 16).
func (st *state) holders(p, id string) []string {
	return slices.DeleteFunc(slices.Clone(st.profiles), func(q string) bool { return q == p || !slices.Contains(st.layers[q].bundles, id) })
}

func (s served) Enable(ctx context.Context, r operations.RowRequest) (operations.Change, error) {
	return do(s, "Enable", func() (operations.Change, error) {
		ch, _, err := s.f.row(ctx, r, true)
		return ch, err
	})
}

func (s served) Disable(ctx context.Context, r operations.RowRequest) (operations.Change, error) {
	return do(s, "Disable", func() (operations.Change, error) {
		ch, res, err := s.f.row(ctx, r, false)
		if !res.kept || !res.wrote && !res.left {
			return ch, err
		}
		return s.f.stop(r.Home, s.f.originOf(r.Profile, r.Row), res.left, ch, err)
	})
}

// row writes the enabled departure of r.Row from the Rendered of the config, or drops
// the one the profile holds, after the rules of that Rendered.
func (f *Fake) row(ctx context.Context, r operations.RowRequest, on bool) (operations.Change, rowResult, error) {
	rd, command := f.cfg.Rendered[r.Profile], reload.CommandEnable
	err := cmp.Or(homeOf(r.Home), f.composes(r.Profile))
	switch {
	case err != nil:
	case !on:
		command, err = reload.CommandDisable, operations.CannotDisable(rd, r.Profile, r.Row)
	case !slices.ContainsFunc(rd.Composition.Rows, func(x launch.Row) bool { return x.ID == r.Row }):
		err = refused("%s composes no row %q", r.Profile, r.Row)
	}
	if err != nil {
		return operations.Change{}, rowResult{}, err
	}
	var ch operations.Change
	var res rowResult
	id := f.originOf(r.Profile, r.Row)
	var renderNotes []string
	noWrite := errors.New("no departure to write")
	ch, res.kept, err = f.change(ctx, r.Caller, r.Home, r.Profile, command, r.Row, &ch, func(l *layer, st *state) error {
		// A remote row is enabled only with its endpoint and its pin (ADR-061 decision 52).
		if x, ok := st.remote[id]; on && ok && (x.endpoint == "" || x.pin == "") {
			return refused("%s holds no endpoint or no pin of %s: run \"aiopsctl plugin start %s\"", r.Home, id, id)
		}
		// A value that the bundle layers give the row is no departure (08:375).
		old, held := l.enabled[r.Row]
		if i := slices.IndexFunc(rd.Composition.Rows, func(x launch.Row) bool { return x.ID == r.Row }); i >= 0 && rd.Composition.Rows[i].Enabled == on {
			if held {
				delete(l.enabled, r.Row)
				res.wrote = true
			}
		} else if !held || old != on {
			l.enabled[r.Row] = on
			res.wrote = true
		}
		if _, remote := st.remote[id]; !on && remote {
			res.left = f.stillEnabled(l, r.Profile, id, r.Row) || f.enabledElsewhere(st, r.Profile, id, r.Row, &renderNotes)
			if res.wrote && !res.left {
				st.revoke(id)
			}
		}
		if !res.wrote {
			// Return before change commits a copied profile or asks the process.
			return noWrite
		}
		return nil
	})
	if err == noWrite {
		res.kept, err = true, nil
		// A process that runs the profile is given the layers as they stand, but for a disable of
		// a remote row (ADR-061 decision 17).
		if _, remote := f.cfg.Remote[id]; (on || !remote) && (r.Reload != nil || f.cfg.Result != nil || f.cfg.Process != "") {
			keeps, restores := f.submission(ctx, r.Caller, command, &ch)
			err = shown(&ch, cmp.Or(restores, keeps), command, r.Row)
		}
	}
	if res.kept {
		ch.Notes = append(ch.Notes, renderNotes...)
	}
	return ch, res, err
}

// stillEnabled checks the other rows of the changed profile under layer l
// (ADR-061 decision 49).
func (f *Fake) stillEnabled(l *layer, profile, id, row string) bool {
	for _, r := range f.cfg.Rendered[profile].Composition.Rows {
		if r.Plugin != id || r.ID == row {
			continue
		}
		on := r.Enabled
		if v, ok := l.enabled[r.ID]; ok {
			on = v
		}
		if on {
			return true
		}
	}
	return false
}

// enabledElsewhere reports whether an enabled row of a profile other than profile
// names id, from the Rendered of the config and the departures of the home's layers
// (ADR-061 decision 49; ADR-063 decision 68).
func (f *Fake) enabledElsewhere(st *state, profile, id, row string, notes *[]string) bool {
	for _, p := range slices.Sorted(maps.Keys(st.layers)) {
		if p == profile {
			continue
		}
		if err := f.composes(p); err != nil {
			*notes = append(*notes, fmt.Sprintf("%s does not render, so no row of it is read as naming %s: %v", p, id, err))
			continue
		}
		l := st.layers[p]
		named := false
		for _, r := range f.cfg.Rendered[p].Composition.Rows {
			if r.Plugin != id {
				continue
			}
			named = true
			on := r.Enabled
			if v, ok := l.enabled[r.ID]; ok {
				on = v
			}
			if on {
				return true
			}
		}
		if !named {
			if on, ok := l.enabled[row]; ok && on {
				return true
			}
		}
	}
	return false
}

// Remove takes an installed artifact only (ADR-047 decision 10; ADR-062 decision 12),
// from a profile that composes, drops the enabled departures of its rows, so a later
// install leaves them disabled, and deletes the files only when no profile names
// the id and the submission succeeded or no process was running.
func (s served) Remove(ctx context.Context, r operations.RemoveRequest) (operations.Change, error) {
	return do(s, "Remove", func() (operations.Change, error) {
		var ch operations.Change
		var left bool
		ch, kept, err := s.f.change(ctx, r.Caller, r.Home, r.Profile, reload.CommandRemove, r.ID, &ch, func(l *layer, st *state) error {
			i, err := slices.Index(l.bundles, r.ID), cmp.Or(operations.CannotRemove(s.f.cfg.Rendered[r.Profile], r.Profile, r.ID), s.f.composes(r.Profile))
			switch _, kept := st.kept[r.ID]; {
			case i < 0:
				return refused("%s does not install %s", r.Profile, r.ID)
			case !kept:
				return refused("%s is no installed artifact of %s: plugin remove takes the plugin id of one, with its kept files", r.ID, r.Profile)
			case err != nil:
				return err
			}
			ch.Artifact = operations.Locked{ID: r.ID, Digest: st.kept[r.ID]}
			l.bundles = slices.Delete(l.bundles, i, i+1)
			l.locked = slices.DeleteFunc(l.locked, func(e operations.Locked) bool { return e.ID == r.ID })
			maps.DeleteFunc(l.enabled, func(id string, _ bool) bool { return strings.HasPrefix(id, operations.Group(r.ID)+":") })
			// An outcome of Process takes precedence over Result. The edit and
			// stop may stand without a verdict, but the files must stay.
			cfg := &s.f.cfg
			if cfg.Process == "" && len(st.holders(r.Profile, r.ID)) == 0 &&
				(cfg.Result == nil || operations.Shows(cfg.Result, reload.CommandRemove, r.ID)) {
				delete(st.kept, r.ID)
			}
			if _, remote := st.remote[r.ID]; remote {
				left = s.f.enabledElsewhere(st, r.Profile, r.ID, s.f.rowOf(r.ID), &ch.Notes)
				if !left {
					st.revoke(r.ID)
				}
			}
			return nil
		})
		if !kept {
			return ch, err
		}
		ch, err = s.f.stop(r.Home, r.ID, left, ch, err)
		return ch, errors.Join(err, s.f.unrender(ctx, r.Home, r.ID, ch))
	})
}

// Purge asks the running process of the config under the lock of the home, and leaves the
// home as it is.
func (s served) Purge(ctx context.Context, r operations.PurgeRequest) (operations.Purged, error) {
	return do(s, "Purge", func() (operations.Purged, error) {
		if err := cmp.Or(operations.PurgeForm(r), homeOf(r.Home), operations.ProfileName(r.Profile)); err != nil {
			return operations.Purged{}, err
		}
		_, unlock, err := s.f.lock(ctx, r.Home)
		if err != nil {
			return operations.Purged{}, err
		}
		defer unlock()
		var purged *wire.Purged
		no := wire.NewError("no durable row serves this process", wire.CauseUnavailable)
		switch cfg := &s.f.cfg; {
		case r.Purger != nil:
			purged, no = r.Purger(ctx, r.Scope, r.ExternalCleared)
		case cfg.Purge != nil:
			purged, no = cfg.Purge(r.Scope, r.ExternalCleared)
		case cfg.Process == operations.ReasonNoAnswer:
			return operations.Purged{}, refused("the process took no request: nothing was purged of %s", r.Scope)
		case cfg.Process == operations.VerdictUnknown:
			return operations.Purged{}, operations.NotPurged(r.Scope, cfg.Process)
		case !cfg.Running && cfg.Process == "" && cfg.Result == nil:
			return operations.Purged{}, refused("no process runs %s on %s: nothing was purged of %s", r.Profile, r.Home, r.Scope)
		}
		return operations.PurgeAnswer(r.Scope, purged, no)
	})
}

// composes refuses a change of profile whose Rendered in the config holds an error, as
// the row keeps a change only when the changed profile renders.
func (f *Fake) composes(profile string) error {
	for _, d := range f.cfg.Rendered[profile].Diagnostics {
		if !d.Warning {
			return refused("%s does not compose: %s", profile, d.Text)
		}
	}
	return nil
}

// copyProfile copies the shipped profile into st where the home holds none, and says
// whether it did.
func (f *Fake) copyProfile(st *state, profile string) (bool, error) {
	if slices.Contains(st.profiles, profile) {
		return false, nil
	}
	b, ok := f.cfg.Shipped["profiles/"+profile+"/profile.yaml"]
	if !ok {
		return false, refused("neither the home nor the binary holds the profile %s", profile)
	}
	st.profiles = append(st.profiles, profile)
	slices.Sort(st.profiles)
	// Shipped profiles use a single inline bundle list after any comments.
	var l layer
	for line := range strings.Lines(string(b)) {
		list, ok := strings.CutPrefix(strings.TrimSpace(line), "bundles:")
		if !ok {
			continue
		}
		list, _, _ = strings.Cut(list, "#")
		for item := range strings.SplitSeq(strings.Trim(strings.TrimSpace(list), "[]"), ",") {
			if name := strings.TrimSpace(item); name != "" {
				l.bundles = append(l.bundles, name)
			}
		}
		break
	}
	st.layers[profile] = l
	return true, nil
}

// change runs edit on the layer of profile under the lock of the home, after a copy of
// the shipped profile where the home holds none, and answers the submission of
// command on target by the config: with no Result and no Process no process runs; a
// Result that does not pass and a refusal of Process restore the home; a pass that does
// not show the change and the other outcomes of Process keep it, and each fails with
// ErrSubmission.
func (f *Fake) change(ctx context.Context, c operations.Caller, home, profile, command, target string, ch *operations.Change, edit func(*layer, *state) error) (operations.Change, bool, error) {
	if err := homeOf(home); err != nil {
		return *ch, false, err
	}
	if err := operations.ProfileName(profile); err != nil {
		return *ch, false, err
	}
	var notes []string
	var submit error // the outcome of a submission that keeps the files
	written, err := f.write(ctx, home, func(st *state) error {
		if copied, err := f.copyProfile(st, profile); err != nil {
			return err
		} else if copied {
			notes = append(notes, "copied the shipped profile "+profile)
		}
		l := st.layers[profile]
		l.bundles, l.locked, l.enabled = slices.Clone(l.bundles), slices.Clone(l.locked), maps.Clone(l.enabled)
		if l.enabled == nil {
			l.enabled = map[string]bool{}
		}
		if err := edit(&l, st); err != nil {
			return err
		}
		st.layers[profile] = l
		var err error
		submit, err = f.submission(ctx, c, command, ch)
		if err != nil {
			return err
		}
		return nil
	})
	kept := err == nil
	if kept {
		ch.Notes = slices.Concat(written, notes, ch.Notes)
	} else {
		ch.Notes = written
	}
	if err == nil {
		err = shown(ch, submit, command, target)
	}
	return *ch, kept, err
}

// submission is the outcome of a submission of command, which the queue of c gives, or the config
// where c hands none over: keeps is the error of one after which the files stay, and restores that
// of one after which they do not.
func (f *Fake) submission(ctx context.Context, c operations.Caller, command string, ch *operations.Change) (keeps, restores error) {
	if c.Reload != nil {
		ch.Result, keeps, restores = here(ctx, c, command, ch)
		return keeps, restores
	}
	ch.Result = f.cfg.Result
	switch s := f.cfg.Process; {
	case s == operations.SubmitRefused:
		ch.Error = wire.NewError("the queue is full", wire.CauseQueueFull)
		return nil, fmt.Errorf("%w: %s: %s", operations.ErrSubmission, s, ch.Error.Text)
	case s == operations.ReasonNoAnswer:
		ch.Outcome, ch.Reason = operations.RestartRequired, s
		return fmt.Errorf("%w: restart-required: the process took no request; the change applies at the next start", operations.ErrSubmission), nil
	case s != "": // NoFinalResult, an id of each submission, or VerdictUnknown, of the one
		ch.IDs, ch.Last = []reload.ID{1}, reload.Queued
		if s == operations.NoFinalResult {
			ch.IDs = append(ch.IDs, 2)
		}
		return fmt.Errorf("%w: %s: operation %v, last status %q", operations.ErrSubmission, s, ch.IDs, ch.Last), nil
	case ch.Result == nil:
		ch.Outcome = operations.NotRunning
	case ch.Result.Status != reload.Passed:
		return nil, fmt.Errorf("%w: %s", operations.ErrSubmission, ch.Result.Status)
	}
	return nil, nil
}

// shown is the error of a submission that kept the files: err, or that of a result which
// passed and does not show the change.
func shown(ch *operations.Change, err error, command, target string) error {
	if err == nil && ch.Result != nil && !operations.Shows(ch.Result, command, target) {
		err = fmt.Errorf("%w: passed, and a later layer overrides %s %s", operations.ErrSubmission, command, target)
	}
	return err
}

// here submits command to the queue of c, once. kept is the error of an outcome that keeps the change.
func here(ctx context.Context, c operations.Caller, command string, ch *operations.Change) (w *wire.Result, kept, restore error) {
	id, err := c.Reload.Submit(ctx, reload.Op{Source: reload.SourcePrefix + command, Actor: c.Actor, AcceptLoss: c.AcceptLoss})
	if err != nil {
		ch.Error = wire.EncodeError(err)
		return nil, nil, fmt.Errorf("%w: %s: %s", operations.ErrSubmission, operations.SubmitRefused, ch.Error.Text)
	}
	ch.IDs = append(ch.IDs, id)
	if now, ok := c.Reload.Result(id); ok && !now.Status.Done() && c.Told != nil {
		c.Told(wire.EncodeResult(now))
	}
	r, err := c.Reload.Await(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", operations.ErrSubmission, operations.VerdictUnknown, err), nil
	}
	end := wire.EncodeResult(r)
	if ch.Last = r.Status; r.Status != reload.Passed {
		restore = fmt.Errorf("%w: %s", operations.ErrSubmission, r.Status)
	}
	return &end, nil, restore
}
