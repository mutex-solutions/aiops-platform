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
	configs map[string]rowConfig              // profile departures, by row ID
	keeps   map[string]map[string]keptSetting // saved departures, by keep name and row ID
}

// rowResult says whether the change was kept and which remote units it affected.
type rowResult struct {
	kept  bool
	units []rowUnit
}

type rowUnit struct {
	id, row     string
	wrote, left bool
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
		if err := cmp.Or(homeOf(r.Home), operations.ProfileName(r.Profile)); err != nil {
			return ch, err
		}
		if r.Incoming != "" { // what it packed stands for what aiopsctl left there
			r.Spec = s.f.byDigest(r.Incoming)
		}
		a, via, err := s.f.artifactFor(ctx, operations.SpecRequest{Caller: r.Caller, Home: r.Home, Spec: r.Spec, Index: r.Index})
		if err != nil {
			return ch, err
		}
		if r.Digest != "" && r.Digest != a.in.Digest {
			return ch, &operations.Stop{Cause: operations.StopGate, Reason: "The artifact is not the digest that was reviewed."}
		}
		stage(r.Caller, operations.StageFetched)
		signer, err := s.f.trustedKey(r.Home, a)
		if err != nil {
			return ch, &operations.Stop{Cause: operations.StopUntrusted, Reason: strings.TrimPrefix(err.Error(), operations.ErrRefused.Error()+": ")}
		}
		stage(r.Caller, operations.StageVerified)
		for _, c := range ch.Verdict.Clauses {
			if c.Outcome == launch.OutcomeDeny && err == nil {
				err = &operations.Stop{Cause: operations.StopGate, Reason: fmt.Sprintf("check %d denies: %s", c.Check, c.Reason)}
			}
		}
		switch {
		case err != nil:
			return ch, err
		case ch.Verdict.RebuildRequired:
			ch.DistLines = []string{"plugins:", fmt.Sprintf("  - {module: %s, version: %s, sum: %s}", a.module[0], a.module[1], a.module[2])}
			return ch, &operations.Stop{Cause: operations.StopRebuild, Reason: "The distribution does not link the artifact's module."}
		case r.Profile == "cli" && !slices.Contains(a.in.Runtimes, "inproc"):
			return ch, refused("into the profile cli only in-process code installs (ADR-061 decision 40)")
		}
		ch.Artifact = operations.Locked{ID: a.in.ID, Digest: a.in.Digest}
		ch, _, err = s.f.change(ctx, r.Caller, r.Home, r.Profile, reload.CommandInstall, a.in.ID, &ch, func(l *layer, st *state) error {
			if slices.ContainsFunc(st.records, func(x operations.Record) bool {
				return x.Kind == "artifact" && x.ID == a.in.ID && x.Signer != signer && x.Signer != "unsigned"
			}) {
				return &operations.Stop{Cause: operations.StopKey, Reason: "The artifact was installed by another key."}
			}
			held, kept := st.holders(r.Profile, a.in.ID), st.kept[a.in.ID]
			clash := slices.IndexFunc(l.bundles, func(b string) bool { return operations.Group(b) == operations.Group(a.in.ID) })
			switch {
			case len(held) > 0 && kept != a.in.Digest:
				return refused("the profiles %s name %s at %s, and a site holds one digest of a plugin id (ADR-047 decision 7)",
					strings.Join(held, ", "), a.in.ID, cmp.Or(kept, "no kept files"))
			case slices.Contains(l.bundles, a.in.ID):
				return &operations.Stop{Cause: operations.StopInstalled, Reason: "The profile already installs the artifact."}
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
		if res.kept {
			for _, u := range res.units {
				if u.wrote || u.left {
					ch, err = s.f.stop(r.Home, u.id, u.left, ch, err)
				}
			}
		}
		return ch, err
	})
}

// row writes the enabled departures together, or drops those that repeat the bundle.
func (f *Fake) row(ctx context.Context, r operations.RowRequest, on bool) (operations.Change, rowResult, error) {
	rd, command := f.cfg.Rendered[r.Profile], reload.CommandEnable
	if !on {
		command = reload.CommandDisable
	}
	if err := cmp.Or(homeOf(r.Home), f.composes(r.Profile)); err != nil {
		return operations.Change{}, rowResult{}, err
	}
	ids := append([]string{r.Row}, r.More...)
	var site operations.Site
	if (r.Person || len(r.More) > 0) && f.cfg.Site != nil {
		var err error
		site, err = f.cfg.Site(ctx, operations.SiteRequest{Caller: r.Caller, Home: r.Home, Profile: r.Profile})
		if err != nil {
			return operations.Change{}, rowResult{}, err
		}
	}
	var ch operations.Change
	var res rowResult
	var renderNotes []string
	var wrote bool
	noWrite := errors.New("no departure to write")
	ch, kept, err := f.change(ctx, r.Caller, r.Home, r.Profile, command, r.Row, &ch, func(l *layer, st *state) error {
		if len(ids) > 1 && !on {
			rd.Composition.Rows, rd.Keys = slices.Clone(rd.Composition.Rows), slices.Clone(rd.Keys)
		}
		var owner, plugin string
		for i, id := range ids {
			if id == "" || slices.Contains(ids[:i], id) {
				return usage("a row switch takes each row once, not %q", id)
			}
			x, err := rowOfChange(rd, r, id, on)
			if err != nil {
				return err
			}
			added := x.Origin
			if !slices.Contains(l.bundles, added) {
				added = ""
			}
			for _, a := range site.Added {
				if slices.ContainsFunc(a.Rows, func(row operations.AddedRow) bool { return row.ID == id }) {
					added = a.ID
					break
				}
			}
			if added == "" && !on && operations.Lost(rd, id) {
				for _, b := range l.bundles {
					if group := operations.Group(b); group != "" && (id == group || strings.HasPrefix(id, group+":")) {
						added = b
						break
					}
				}
			}
			if i == 0 {
				owner, plugin = added, x.Plugin
			}
			if added != owner {
				owner = ""
			}
			if x.Plugin != plugin || strings.HasPrefix(plugin, "core:") {
				plugin = ""
			}
			if i > 0 && owner == "" && plugin == "" {
				return usage("rows of one switch must belong to the same plugin or bundle")
			}
			if r.Person {
				blocked := x.Denied || slices.Contains(rd.Composition.Lost, id) ||
					slices.ContainsFunc(rd.Admission.Denied, func(d launch.Denial) bool { return d.Row == id }) ||
					slices.ContainsFunc(site.Blocked, func(b operations.Blocked) bool { return b.Row == id })
				if added == "" && (on || !blocked) {
					return operations.ErrNotAdded
				}
				if on && slices.ContainsFunc(x.Registers, func(s string) bool { return s == "identities" || strings.EqualFold(s, "chatSurfaces") }) {
					return operations.ErrTwoPeople
				}
			}
			u, remote := st.remote[x.Origin]
			if on && remote && (u.endpoint == "" || u.pin == "") {
				return refused("%s holds no endpoint or no pin of %s: run \"aiopsctl plugin start %s\"", r.Home, x.Origin, x.Origin)
			}
			changed := switchRow(l, x, on)
			wrote = wrote || changed
			if len(ids) > 1 && !on {
				if j := slices.IndexFunc(rd.Composition.Rows, func(row launch.Row) bool { return row.ID == id }); j >= 0 {
					rd.Composition.Rows[j].Enabled = false
				}
				for j, k := range rd.Keys {
					if slices.Contains(rd.Required.Keys, k.Name) && slices.Equal(k.Rows, []string{id}) {
						return refused("%s is the last enabled provider of the required key %s", id, k.Name)
					}
					rd.Keys[j].Rows = slices.DeleteFunc(slices.Clone(k.Rows), func(row string) bool { return row == id })
				}
			}
			if !on && remote {
				if j := slices.IndexFunc(res.units, func(u rowUnit) bool { return u.id == x.Origin }); j >= 0 {
					res.units[j].wrote = res.units[j].wrote || changed
				} else {
					res.units = append(res.units, rowUnit{id: x.Origin, row: id, wrote: changed})
				}
			}
		}
		for i := range res.units {
			u := &res.units[i]
			u.left = f.stillEnabled(l, r.Profile, u.id) || f.enabledElsewhere(st, r.Profile, u.id, u.row, &renderNotes)
			if u.wrote && !u.left {
				st.revoke(u.id)
			}
		}
		if !wrote {
			// Return before change commits a copied profile or asks the process.
			return noWrite
		}
		return nil
	}, r.More...)
	res.kept = kept
	if err == noWrite {
		res.kept, err = true, nil
		// A process that runs the profile is given the layers as they stand, but for a disable of
		// a remote row (ADR-061 decision 17).
		if (len(res.units) == 0 || len(r.More) != 0) && (r.Reload != nil || f.cfg.Result != nil || f.cfg.Process != "") {
			keeps, restores := f.submission(ctx, r.Caller, command, &ch)
			err = shown(&ch, cmp.Or(restores, keeps), command, r.Row, r.More...)
		}
	}
	if res.kept {
		ch.Notes = append(ch.Notes, renderNotes...)
	}
	return ch, res, err
}

func rowOfChange(rd launch.Rendered, r operations.RowRequest, id string, on bool) (launch.Row, error) {
	if !on {
		if err := operations.CannotDisable(rd, r.Profile, id); err != nil {
			return launch.Row{}, err
		}
	}
	for _, x := range rd.Composition.Rows {
		if x.ID == id {
			if x.Enabled != on && x.EnabledBy.Number >= 3 {
				return launch.Row{}, fmt.Errorf("%w: %s", operations.ErrLayer, id)
			}
			return x, nil
		}
	}
	if !on && operations.Lost(rd, id) {
		return launch.Row{ID: id, Enabled: true}, nil
	}
	return launch.Row{}, refused("%s composes no row %q", r.Profile, id)
}

// A value that the bundle layers give the row is no departure (08:375).
func switchRow(l *layer, x launch.Row, on bool) bool {
	old, held := l.enabled[x.ID]
	if x.Enabled == on {
		delete(l.enabled, x.ID)
		return held
	}
	l.enabled[x.ID] = on
	return !held || old != on
}

// stillEnabled checks the other rows of the changed profile under layer l
// (ADR-061 decision 49).
func (f *Fake) stillEnabled(l *layer, profile, id string) bool {
	for _, r := range f.cfg.Rendered[profile].Composition.Rows {
		if r.Plugin != id {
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
		var site operations.Site
		if r.Person && s.f.cfg.Site != nil {
			var err error
			site, err = s.f.cfg.Site(ctx, operations.SiteRequest{Caller: r.Caller, Home: r.Home, Profile: r.Profile})
			if err != nil {
				return operations.Change{}, err
			}
		}
		var ch operations.Change
		var left bool
		ch, kept, err := s.f.change(ctx, r.Caller, r.Home, r.Profile, reload.CommandRemove, r.ID, &ch, func(l *layer, st *state) error {
			i, err := slices.Index(l.bundles, r.ID), cmp.Or(operations.CannotRemove(s.f.cfg.Rendered[r.Profile], r.Profile, r.ID), s.f.composes(r.Profile))
			switch _, kept := st.kept[r.ID]; {
			case r.Person && (s.f.cfg.Site == nil && (i < 0 || !kept) || s.f.cfg.Site != nil && !slices.ContainsFunc(site.Added, func(a operations.Added) bool { return a.ID == r.ID })):
				return operations.ErrNotAdded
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
	st.layers[profile] = layer{bundles: shippedBundles(b)}
	return true, nil
}

// Shipped profiles use a single inline bundle list after any comments.
func shippedBundles(b []byte) []string {
	var out []string
	for line := range strings.Lines(string(b)) {
		list, ok := strings.CutPrefix(strings.TrimSpace(line), "bundles:")
		if !ok {
			continue
		}
		list, _, _ = strings.Cut(list, "#")
		for item := range strings.SplitSeq(strings.Trim(strings.TrimSpace(list), "[]"), ",") {
			if name := strings.TrimSpace(item); name != "" {
				out = append(out, name)
			}
		}
		break
	}
	return out
}

// change runs edit on the layer of profile under the lock of the home, after a copy of
// the shipped profile where the home holds none, and answers the submission of
// command on target by the config: with no Result and no Process no process runs; a
// Result that does not pass and a refusal of Process restore the home; a pass that does
// not show the change and the other outcomes of Process keep it, and each fails with
// ErrSubmission.
func (f *Fake) change(ctx context.Context, c operations.Caller, home, profile, command, target string, ch *operations.Change, edit func(*layer, *state) error, more ...string) (operations.Change, bool, error) {
	if err := homeOf(home); err != nil {
		return *ch, false, err
	}
	if err := operations.ProfileName(profile); err != nil {
		return *ch, false, err
	}
	var notes []string
	var submit error // the outcome of a submission that keeps the files
	staged := func(name string) {
		if command == configureCommand && c.Stage != nil {
			c.Stage(name)
		} else {
			stage(c, name)
		}
	}
	written, err := f.writeWith(ctx, home, func(st *state) error {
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
		return nil
	}, func() {
		if command == reload.CommandInstall {
			stage(c, operations.StageFits)
		}
	}, func() error {
		staged(operations.StageWritten)
		if err := ctx.Err(); err != nil {
			return err
		}
		var restore error
		submit, restore = f.submission(ctx, c, command, ch)
		return restore
	}, func() {
		staged(operations.StageRestored)
	})
	kept := err == nil
	if kept {
		ch.Notes = slices.Concat(written, notes, ch.Notes)
	} else {
		ch.Notes = written
	}
	if err == nil {
		err = shown(ch, submit, command, target, more...)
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
func shown(ch *operations.Change, err error, command, target string, more ...string) error {
	if err == nil && ch.Result != nil {
		for _, id := range append([]string{target}, more...) {
			if !operations.Shows(ch.Result, command, id) {
				return fmt.Errorf("%w: passed, and a later layer overrides %s %s", operations.ErrSubmission, command, id)
			}
		}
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
	stage(c, operations.StageSubmitted)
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

func stage(c operations.Caller, name string) {
	if c.Reload != nil && c.Stage != nil {
		c.Stage(name)
	}
}
