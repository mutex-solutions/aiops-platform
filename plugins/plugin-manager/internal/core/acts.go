// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const (
	maxActRows = 64
	maxSays    = 2 * 1024
	stageWait  = 250 * time.Millisecond
)

// activity follows one act until the journal has its end, even over activations.
type activity struct {
	record  def.Act
	ask     def.Ask
	before  map[string]plugininventory.Row
	command string
	change  operations.Change
	back    []operations.RowConfig
	left    map[string]configState
	wasOn   map[string]bool
}

func actIDOK(id string) bool {
	if len(id) != 64 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

// form checks that there is a bounded, unambiguous request to record, before asking the site.
func form(q def.Ask) error {
	if !actIDOK(q.ID) || len(q.Rows) > maxActRows {
		return fmt.Errorf("%w: an act needs an id of 64 hex digits and at most %d rows", operations.ErrUsage, maxActRows)
	}
	for _, text := range append([]string{q.Do, q.Spec, q.Index, q.Digest, q.Target, q.Undoes}, q.Rows...) {
		if text != "" && !oneLine(text) {
			return fmt.Errorf("%w: the text of an act must fit on one line of at most %d bytes", operations.ErrUsage, maxText)
		}
	}
	if (q.Do != def.Configure || q.Undoes != "") && (q.On || len(q.Settings) != 0) {
		return fmt.Errorf("%w: settings and on are only for configure", operations.ErrUsage)
	}
	var ok bool
	switch {
	case q.Undoes != "":
		ok = actIDOK(q.Undoes) && q.Do == "" && q.Spec == "" && q.Index == "" && q.Digest == "" && q.Target == "" && len(q.Rows) == 0
	case q.Do == def.Install:
		ok = q.Spec != "" && q.Digest != "" && q.Target == "" && len(q.Rows) == 0
	case q.Do == def.Enable || q.Do == def.Disable:
		ok = len(q.Rows) != 0 && !slices.Contains(q.Rows, "") && q.Target == "" && q.Spec == "" && q.Index == "" && q.Digest == ""
	case q.Do == def.Remove:
		ok = q.Target != "" && len(q.Rows) == 0 && q.Spec == "" && q.Index == "" && q.Digest == ""
	case q.Do == def.Configure:
		ok = len(q.Rows) == 0 && q.Target == "" && q.Spec == "" && q.Index == "" && q.Digest == "" && len(q.Settings) > 0 && len(q.Settings) <= maxActRows
	}
	if !ok {
		return fmt.Errorf("%w: the fields do not name an install, a switch, a removal, a configure or an act to undo", operations.ErrUsage)
	}
	return nil
}

func installForm(q def.Ask) error {
	sum, ok := strings.CutPrefix(q.Digest, "sha256:")
	if !ok || !actIDOK(sum) || sum != strings.ToLower(sum) {
		return fmt.Errorf("%w: install needs the sha256 digest that was read", operations.ErrUsage)
	}
	if err := noPath(q.Spec); err != nil || operations.BundleName(q.Spec) {
		return fmt.Errorf("%w: an install needs an oci:// reference or an id of an index, not a path or a release bundle", operations.ErrUsage)
	}
	return nil
}

// Start returns the same snapshot it wrote, before the tracked work takes its turn.
func (v view) Start(ctx context.Context, q def.Ask) (def.Act, error) {
	m := v.m
	accepted := make(chan end[def.Act], 1)
	_, err := track(m, ctx, func(std context.Context) (struct{}, error) {
		q = cloneSettings(q)
		a, fresh, err := m.recordAct(std, q)
		var work *activity
		if err == nil && fresh {
			work = &activity{record: copyAct(a), ask: q}
		}
		accepted <- end[def.Act]{a, err}
		if work != nil {
			_, _ = m.change(std, changeRequest{}, nil, nil, work)
		}
		return struct{}{}, nil
	})
	if err != nil {
		return def.Act{}, err
	}
	answer := <-accepted
	if answer.err != nil && m.act.Std().Err() != nil {
		return answer.v, fmt.Errorf("%w: %w", kernel.ErrInactive, answer.err)
	}
	return answer.v, answer.err
}

func (m *manager) recordAct(std context.Context, q def.Ask) (a def.Act, fresh bool, err error) {
	defer func() {
		if recover() != nil {
			m.log.Error("writing the request of an act panicked")
			a, fresh, err = def.Act{}, false, errors.New("the act could not be recorded")
		}
	}()
	bound, cancel := context.WithTimeout(std, writeWait)
	defer cancel()
	a, fresh, err = m.acceptAct(bound, q)
	if err == nil && !fresh && a.End == def.EndPassed {
		a.Undo, _ = m.undo(bound, a)
	}
	return a, fresh, err
}

func copyAct(a def.Act) def.Act {
	a.Rows, a.Stages, a.Restarted = slices.Clone(a.Rows), slices.Clone(a.Stages), slices.Clone(a.Restarted)
	a.Fields = slices.Clone(a.Fields)
	return a
}

func (m *manager) acceptAct(ctx context.Context, q def.Ask) (def.Act, bool, error) {
	if err := form(q); err != nil {
		return def.Act{}, false, err
	}
	q.Rows = slices.Clone(q.Rows)
	if len(q.Rows) == 0 {
		q.Rows = nil
	}
	slices.Sort(q.Rows)
	who, _ := identities.FromContext(ctx)
	if !oneLine(who.Subject()) {
		return def.Act{}, false, fmt.Errorf("%w: the subject of the caller does not fit the record", operations.ErrUsage)
	}
	rows, fields, err := configNames(q.Settings)
	if err != nil {
		return def.Act{}, false, err
	}
	form, err := m.formDigest(q)
	if err != nil {
		return def.Act{}, false, err
	}
	m.actWrites.Lock()
	defer m.actWrites.Unlock()
	if err := ctx.Err(); err != nil {
		return def.Act{}, false, err
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	a := def.Act{ID: q.ID, Do: q.Do, Rows: q.Rows, Undoes: q.Undoes, By: who.Subject(), At: now, Stages: []def.Stage{{Name: def.StageAsked, At: now}}}
	if q.Do == def.Configure {
		a.Rows, a.Fields, a.On = rows, fields, q.On
	}
	if q.Do == def.Install && installForm(q) == nil {
		a.Spec, a.Index, a.Digest = q.Spec, q.Index, q.Digest
		if id, version, ok := operations.IndexSpec(a.Spec); ok {
			a.Target, a.Version = id, version
		}
	}
	if q.Do == def.Remove && pluginID(q.Target) {
		a.Target = q.Target
	}
	a, stored, fresh, err := m.acts.insert(ctx, a, form)
	if err != nil {
		return def.Act{}, false, err
	}
	if fresh {
		m.journal.update(func() { m.journal.live[a.ID] = true })
	} else if a.By != who.Subject() || stored != form {
		return def.Act{}, false, fmt.Errorf("%w: this act id belongs to another form or caller", operations.ErrUsage)
	}
	return a, fresh, nil
}

func pluginID(s string) bool {
	id, _, ok := operations.IndexSpec(s)
	return ok && id == s && len(s) <= wire.MaxScope
}

func (m *manager) settlingAct(ctx context.Context, a *activity, id reload.ID) (ch operations.Change, err error) {
	defer func() {
		if recover() != nil {
			m.log.Error("settling an act panicked", "act", a.record.ID)
			err = errors.New("the act stopped unexpectedly while settling")
		}
	}()
	c := m.callerFor(ctx)
	c.Reload = m.queue
	c.Stage = func(stage string) { m.stageAct(a, stage) }
	return m.ops.Settle(ctx, operations.SettleRequest{Caller: c, Home: m.home, ID: id})
}

func (m *manager) performAct(ctx context.Context, a *activity, c operations.Caller, queue *following, ready error) (ch operations.Change, e entry, retErr error) {
	defer func() {
		a.ask.Settings = nil
		if recover() != nil {
			m.log.Error("an act panicked", "act", a.record.ID)
			retErr = errors.New("the act stopped unexpectedly")
			ch = operations.Change{}
		}
		target := a.record.Target
		if target == "" {
			target = a.record.Undoes
			if len(a.record.Rows) != 0 {
				target = a.record.Rows[0]
			}
		}
		e = ended(a.command, target, ch, retErr)
		if a.command == def.Configure {
			delete(e.record.Detail, "composition") // the generation digest also covers settings
		}
		e.act, e.durable = a, true
		e.record.Detail["act"] = a.record.ID
		if rows := strings.Join(a.record.Rows, ", "); rows != "" { // the chain outlives the record
			e.record.Detail["rows"] = safeText(rows, maxText)
		}
		if fields := strings.Join(a.record.Fields, ", "); fields != "" {
			e.record.Detail["fields"] = fields
		}
		if e.change.Digest == "" && a.record.Digest != "" {
			if a.command != def.Configure {
				e.change.Digest = a.record.Digest
			}
			e.record.Detail["digest"] = a.record.Digest
		}
		if e.awaits {
			return
		}
		if e.change.ID != 0 && ch.Result == nil && ctx.Err() != nil {
			e.awaits = true
			return
		}
		if e.end == def.EndRefused {
			e.record.Detail["outcome"] = def.EndRefused
		}
		if e.end != def.EndPassed && (e.end != def.EndUnknown || a.command == def.Configure) {
			e.emit = false
		}
		m.finishActivity(ctx, e.act, ch, retErr, e.end)
	}()
	a.command = a.record.Do
	if a.command == "" {
		a.command = "plugin.undo" // only where no opposite act could be named
	}
	if ready != nil {
		return ch, e, ready
	}
	if err := m.prepareAct(ctx, a); err != nil {
		if ctx.Err() != nil {
			return ch, e, ctx.Err()
		}
		return ch, e, errors.Join(err, operations.ErrRefused)
	}
	m.saveAct(a)
	a.before = m.activationCounts(ctx)
	c.Stage = func(stage string) { m.stageAct(a, stage) }
	c.Told = func(def.Result) {}
	q := changeRequest{do: a.record.Do, target: a.record.Target, spec: a.record.Spec, index: a.record.Index, digest: a.record.Digest, rows: a.record.Rows}
	if q.do == def.Configure {
		q.settings, q.on, q.keep = a.ask.Settings, a.record.On, a.record.ID
		if a.record.Undoes != "" {
			// Back restores the switch with the previous profile settings.
			q.settings, q.back = a.back, a.record.Undoes
		}
	}
	ch, retErr = m.callChange(ctx, c, q)
	if q.do == def.Configure {
		ch.Artifact, ch.Unit, ch.Notes = operations.Locked{}, operations.UnitDone{}, nil
	}
	if ctx.Err() != nil && ch.Result == nil && ch.Error == nil && len(ch.IDs) == 0 && len(queue.ids) != 0 {
		ch.IDs = slices.Clone(queue.ids)
	}
	a.change = ch
	return ch, e, retErr
}

func (m *manager) prepareAct(ctx context.Context, a *activity) error {
	q, r := a.ask, &a.record
	if q.Undoes != "" {
		if err := m.journal.actsSettled(ctx); err != nil {
			return err
		}
		old, err := m.acts.get(ctx, q.Undoes)
		if errors.Is(err, def.ErrNoAct) {
			return fmt.Errorf("%w: that act does not exist", operations.ErrRefused)
		}
		if err != nil {
			return err
		}
		if inverse := opposite(old); inverse != "" {
			r.Do, a.command = inverse, inverse
		} else {
			r.Do = old.Do
		}
		r.Target, r.Title, r.Version, r.Digest = old.Target, old.Title, old.Version, old.Digest
		r.Rows = slices.Clone(old.Rows)
		if r.Do == def.Configure {
			r.Fields = slices.Clone(old.Fields)
			var err error
			a.back, err = m.configBack(ctx, old)
			if err != nil {
				return err
			}
			if len(a.back) == 0 {
				return operations.ErrChanged
			}
			return m.prepareConfigure(ctx, a)
		}
		undo, err := m.undo(ctx, old)
		if err != nil {
			return err
		}
		if undo == "" {
			return fmt.Errorf("%w: that act can no longer be undone", operations.ErrRefused)
		}
		return nil
	}
	switch r.Do {
	case def.Install:
		return installForm(q)
	case def.Configure:
		return m.prepareConfigure(ctx, a)
	case def.Remove:
		if r.Target == "" {
			return fmt.Errorf("%w: remove needs the id of an installed plugin", operations.ErrUsage)
		}
		if site, err := m.site(ctx); err == nil {
			a.describe(site)
		}
	case def.Enable, def.Disable:
		site, err := m.site(ctx)
		if err != nil {
			site = operations.Site{} // the committed composition can still identify a row
		}
		origin, plugin, err := m.rowTarget(site, r.Rows)
		if err != nil {
			return err
		}
		r.Target = origin
		if r.Target == "" {
			r.Target = plugin
		}
		if r.Target == "" {
			r.Target = r.Rows[0] // the library says why an unknown row cannot switch
		}
		a.describe(site)
	}
	return nil
}

func (a *activity) describe(site operations.Site) {
	r := &a.record
	for _, added := range site.Added {
		if added.ID != r.Target && (r.Target != "" || r.Digest == "" || added.Digest != r.Digest) {
			continue
		}
		r.Target, r.Title, r.Version, r.Digest = safeText(added.ID, maxText), safeText(added.Title, maxText), safeText(added.Version, maxText), safeText(added.Digest, maxText)
		if r.Do == def.Install {
			r.Rows = nil
			for _, row := range added.Rows {
				if oneLine(row.ID) {
					r.Rows = append(r.Rows, row.ID)
				}
				if len(r.Rows) == maxActRows {
					break
				}
			}
		}
		break
	}
}

func (m *manager) rowTarget(site operations.Site, rows []string) (origin, plugin string, err error) {
	gen, _ := m.rows.Committed(composition.ScopeProcess)
	for i, row := range rows {
		if i > 0 && row == rows[i-1] {
			return "", "", fmt.Errorf("%w: a switch names each row once", operations.ErrUsage)
		}
		o, p := rowPlugin(site, gen, row)
		if i == 0 {
			origin, plugin = o, p
		} else if origin != o || origin == "" && (plugin == "" || plugin != p) { // a pack and a bundle bring rows of several plugins
			return "", "", fmt.Errorf("%w: the rows of a switch must be of one plugin", operations.ErrUsage)
		}
	}
	return origin, plugin, nil
}

func rowPlugin(site operations.Site, gen composition.Generation, id string) (origin, plugin string) {
	for _, a := range site.Added {
		for _, row := range a.Rows {
			if row.ID == id {
				return a.ID, row.Plugin
			}
		}
	}
	for _, rows := range [][]composition.Row{gen.Rows, gen.Unmounted} {
		for _, row := range rows {
			if row.ID == id {
				return row.Origin, row.Plugin
			}
		}
	}
	return "", ""
}

func (m *manager) stageAct(a *activity, stage string) {
	switch stage {
	case operations.StageFetched, operations.StageVerified, operations.StageFits, operations.StageWritten, operations.StageSubmitted, operations.StageRestored:
		a.record.Stages = append(a.record.Stages, def.Stage{Name: stage, At: time.Now().UTC()})
		m.saveAct(a)
	}
}

// The next write includes any stages that could not be written in time.
func (m *manager) saveAct(a *activity) {
	m.progressMu.Lock()
	m.progress[a.record.ID] = copyAct(a.record)
	m.progressMu.Unlock()
	select {
	case m.progressWake <- struct{}{}:
	default:
	}
}

func (m *manager) writeProgress(ctx context.Context) error {
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return nil
		case <-m.progressWake:
		}
		m.progressMu.Lock()
		pending := m.progress
		m.progress = make(map[string]def.Act)
		m.progressMu.Unlock()
		for _, a := range pending {
			bound, cancel := context.WithTimeout(ctx, stageWait)
			err := m.acts.save(bound, a)
			cancel()
			if err != nil && !errors.Is(err, sql.ErrNotFound) && ctx.Err() == nil {
				m.log.Warn("the progress of an act is late", "act", a.ID)
			}
		}
	}
	return nil
}

func (m *manager) finishActivity(ctx context.Context, a *activity, ch operations.Change, err error, end string) {
	r := &a.record
	defer func() {
		if recover() != nil {
			m.log.Error("the end of an act panicked", "act", r.ID)
			r.End, r.Ended = def.EndUnknown, time.Now().UTC()
			r.Cause, r.Says = wire.CauseUnknown, "the act stopped unexpectedly"
		}
	}()
	if r.Do != def.Configure && pluginID(ch.Artifact.ID) {
		r.Target = ch.Artifact.ID
	}
	if r.Do != def.Configure && r.Digest == "" && oneLine(ch.Artifact.Digest) {
		r.Digest = ch.Artifact.Digest
	}
	if r.Do == def.Install && end == def.EndPassed {
		if site, err := m.site(ctx); err == nil {
			a.describe(site)
		}
	}
	r.End, r.Ended = end, time.Now().UTC()
	if r.Do != def.Configure {
		r.Command = safeText(ch.Unit.Command, maxSays)
	}
	r.Restarted = m.restarted(ctx, a.before, ch)
	if err != nil {
		if r.Do == def.Configure {
			r.Says = configureSays(err)
		} else {
			r.Says = safeText(err.Error(), maxSays)
		}
	}
	if r.Do == def.Configure && end == def.EndPassed {
		a.left = m.configLeft(ctx, a)
	}
	failures := []*wire.Error{ch.Error, resultError(ch.Result), def.Failure(err)}
	if r.Do == def.Configure && failures[2] != nil {
		for _, cause := range []string{wire.CauseConfig, wire.CauseChanged, wire.CauseSecretsWrite} {
			if failures[2].Has(cause) {
				r.Cause = cause
				return
			}
		}
	}
	for _, w := range failures {
		if w != nil && len(w.Causes) != 0 {
			r.Cause = w.Causes[len(w.Causes)-1]
			break
		}
	}
	if r.Cause == "" {
		switch end {
		case def.EndGit:
			r.Cause = wire.CauseGit
		case def.EndUndone:
			r.Cause = wire.CauseVerdict
		case def.EndRefused:
			r.Cause = wire.CauseRefused
		case def.EndUnknown, def.EndInterrupted:
			r.Cause = wire.CauseUnknown
		}
	}
}

func resultError(r *wire.Result) *wire.Error {
	if r == nil {
		return nil
	}
	return r.Error
}

func safeText(s string, limit int) string {
	var out strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) {
			continue
		}
		if out.Len()+utf8.RuneLen(r) > limit {
			break
		}
		out.WriteRune(r)
	}
	return out.String()
}

func (m *manager) activationCounts(ctx context.Context) map[string]plugininventory.Row {
	rows, err := m.inventory.List(ctx)
	if err != nil {
		return nil
	}
	counts := make(map[string]plugininventory.Row, len(rows))
	for _, row := range rows {
		counts[row.ID] = row
	}
	return counts
}

func (m *manager) restarted(ctx context.Context, before map[string]plugininventory.Row, ch operations.Change) []string {
	r := ch.Result
	if r == nil && len(ch.IDs) > 0 {
		if result, ok := m.queue.Result(ch.IDs[len(ch.IDs)-1]); ok {
			w := wire.EncodeResult(result)
			r = &w
		}
	}
	var rows []string
	if r != nil {
		applied := slices.Clone(r.Applied)
		if r.Rollback != nil {
			applied = append(applied, r.Rollback.Applied...)
		}
		if len(applied) > 0 {
			for _, row := range applied {
				switch loader.Outcome(row.Outcome) {
				case loader.Created, loader.Restarted, loader.Unmounted:
					rows = append(rows, row.ID)
				case loader.Removed:
					if before == nil || before[row.ID].Fiber != 0 {
						rows = append(rows, row.ID)
					}
				}
			}
			return restartedIDs(rows)
		}
	}
	if before == nil {
		return nil
	}
	// Without loader outcomes, inventory activation counts and fiber IDs tell starts and stops.
	if after := m.activationCounts(ctx); after != nil {
		for id, row := range after {
			old := before[id]
			if old.Activations != row.Activations || old.Fiber != row.Fiber {
				rows = append(rows, id)
			}
		}
		for id, row := range before {
			if _, there := after[id]; !there && row.Fiber != 0 {
				rows = append(rows, id)
			}
		}
	}
	return restartedIDs(rows)
}

func restartedIDs(rows []string) []string {
	rows = slices.DeleteFunc(rows, func(id string) bool { return !oneLine(id) })
	slices.Sort(rows)
	return slices.Compact(rows)
}

func opposite(a def.Act) string {
	switch a.Do {
	case def.Install:
		return def.Remove
	case def.Enable:
		return def.Disable
	case def.Disable:
		return def.Enable
	case def.Configure:
		return def.Configure
	}
	return ""
}

func (m *manager) undo(ctx context.Context, a def.Act) (string, error) {
	if what := opposite(a); a.End != def.EndPassed || what == "" || a.Undone != "" || a.Target == "" {
		return "", nil
	}
	if a.Do == def.Configure {
		rows, err := m.configBack(ctx, a)
		if len(rows) != 0 {
			return def.Configure, err
		}
		return "", err
	}
	latest, err := m.acts.latest(ctx, a.Target)
	if err != nil && !errors.Is(err, def.ErrNoAct) {
		return "", err
	}
	if latest.ID != a.ID {
		return "", nil
	}
	site, err := m.site(ctx)
	if err != nil {
		return "", err
	}
	return undoAtSite(a, site), nil
}

func undoAtSite(a def.Act, site operations.Site) string {
	for _, added := range site.Added {
		if added.ID != a.Target || added.Why != "" || added.Digest != a.Digest {
			continue
		}
		if a.Do == def.Install {
			if !added.Bundle && len(a.Rows) == len(added.Rows) && !slices.ContainsFunc(added.Rows, func(row operations.AddedRow) bool {
				return row.Enabled || row.EnabledBy.Above() || row.ConfigBy.Above() || !slices.Contains(a.Rows, row.ID)
			}) {
				return def.Remove
			}
			continue
		}
		if !slices.ContainsFunc(a.Rows, func(id string) bool {
			return !slices.ContainsFunc(added.Rows, func(row operations.AddedRow) bool {
				return row.ID == id && row.Enabled == (a.Do == def.Enable) && !row.EnabledBy.Above()
			})
		}) {
			return opposite(a)
		}
	}
	return ""
}

func (v view) Act(ctx context.Context, id string) (def.Act, error) {
	return read(v, ctx, func(ctx context.Context) (def.Act, error) {
		if !actIDOK(id) {
			return def.Act{}, fmt.Errorf("%w: an act id has 64 hex digits", operations.ErrUsage)
		}
		a, err := v.m.acts.get(ctx, id)
		if err == nil {
			a.Undo, _ = v.m.undo(ctx, a) // a site that cannot be read offers no undo
		}
		return a, err
	})
}

func (v view) Acts(ctx context.Context, next string) (def.Page, error) {
	return read(v, ctx, func(ctx context.Context) (def.Page, error) {
		if next != "" && !actIDOK(next) {
			return def.Page{}, fmt.Errorf("%w: the next page needs a cursor from Acts", operations.ErrUsage)
		}
		rows, err := v.m.acts.list(ctx, next)
		if err != nil {
			return def.Page{}, err
		}
		page := def.Page{Acts: rows}
		if len(rows) > actPageSize {
			page.Acts, page.Next = rows[:actPageSize], rows[actPageSize-1].ID
		}
		var site operations.Site
		needSite := true
		latest := make(map[string]string)
		for i, a := range page.Acts {
			if a.End != def.EndPassed || opposite(a) == "" || a.Undone != "" || a.Target == "" {
				continue
			}
			if a.Do == def.Configure {
				page.Acts[i].Undo, _ = v.m.undo(ctx, a)
				continue
			}
			if _, seen := latest[a.Target]; !seen {
				newest, _ := v.m.acts.latest(ctx, a.Target)
				latest[a.Target] = newest.ID
			}
			if latest[a.Target] == a.ID {
				if needSite {
					if at, err := v.m.site(ctx); err == nil {
						site = at
					}
					needSite = false
				}
				page.Acts[i].Undo = undoAtSite(a, site)
			}
		}
		return page, nil
	})
}

func (m *manager) finishAct(ctx context.Context, a def.Act, left map[string]configState) error {
	bound, cancel := context.WithTimeout(ctx, writeWait)
	defer cancel()
	if err := m.acts.finish(bound, a, left); err != nil {
		if !errors.Is(err, sql.ErrNotFound) {
			return err
		}
		if got, err := m.acts.get(bound, a.ID); err != nil || got.End == "" {
			return fmt.Errorf("the end of act %s was not saved: %w", a.ID, sql.ErrNotFound)
		}
	}
	select {
	case m.expiryChanged <- struct{}{}:
	default:
	}
	return nil
}

func (m *manager) interruptActs(ctx context.Context) error {
	m.actWrites.Lock()
	defer m.actWrites.Unlock()
	for after := ""; ; {
		bound, cancel := context.WithTimeout(ctx, writeWait)
		rows, err := m.acts.unfinished(bound, after)
		cancel()
		if err != nil {
			return err
		}
		for _, a := range rows {
			if !m.journal.knows(a.ID) {
				a.End, a.Ended, a.Cause = def.EndInterrupted, time.Now().UTC(), wire.CauseUnknown
				if err := m.finishAct(ctx, a, nil); err != nil {
					return err
				}
			}
			after = a.ID
		}
		if len(rows) < actStoreBatch {
			return nil
		}
	}
}

// A quiet site has no polling: the next timer is at the oldest record's expiry.
func (m *manager) keepActs(ctx context.Context) error {
	startup := true
	for ctx.Err() == nil {
		var err error
		var after time.Duration
		if startup {
			err = m.interruptActs(ctx)
			if err == nil {
				err = m.sweepKept(ctx)
			}
			startup = err != nil
		}
		if err == nil {
			bound, cancel := context.WithTimeout(ctx, writeWait)
			var oldest time.Time
			oldest, err = m.acts.expiry(bound)
			if err == nil && !oldest.IsZero() {
				after = time.Until(oldest.Add(def.ActsKept))
				if after <= 0 {
					err = m.pruneActs(bound)
					startup = err != nil // retry from the kept files if a delete could not be heard
					if err == nil {
						cancel()
						continue
					}
				}
			}
			cancel()
		}
		if err != nil && ctx.Err() == nil {
			m.log.Warn("the retention of acts is late", "error", err)
			after = time.Minute
		}
		var tick <-chan time.Time
		var timer *time.Timer
		if after > 0 {
			timer = time.NewTimer(after)
			tick = timer.C
		}
		select {
		case <-ctx.Done():
		case <-m.expiryChanged:
		case <-tick:
		}
		if timer != nil {
			timer.Stop()
		}
	}
	return nil
}
