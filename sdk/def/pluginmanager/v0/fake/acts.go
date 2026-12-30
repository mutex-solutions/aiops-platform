// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	pm "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const actPageSize = 50

type actRecord struct {
	settings     []operations.RowConfig // held only until the change runs
	form         [sha256.Size]byte
	person       bool
	secretsWrite bool
	pm.Act
}

type actHold struct {
	stage   string
	reached chan struct{}
	end     chan string
}

// HoldAct stops an act at stage, after it becomes visible. Finish with an empty end to let it go on,
// or with an End to close it at that stage. Only EndPassed keeps the planned change.
func (f *Fake) HoldAct(id, stage string) (reached <-chan struct{}, finish func(end string)) {
	h := actHold{stage, make(chan struct{}), make(chan string, 1)}
	f.mu.Lock()
	f.holds[id] = h
	f.mu.Unlock()
	var once sync.Once
	return h.reached, func(end string) { once.Do(func() { h.end <- end }) }
}

// OfferReview scripts what Review answers for spec, independently of Inspect.
func (f *Fake) OfferReview(spec string, r pm.Review) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reviews[spec] = cloneReview(r)
}

func cloneReview(r pm.Review) pm.Review {
	r.Stops, r.Others, r.DistLines = slices.Clone(r.Stops), slices.Clone(r.Others), slices.Clone(r.DistLines)
	a := &r.Added
	a.Support, a.Runtimes, a.Registers, a.Network = slices.Clone(a.Support), slices.Clone(a.Runtimes), slices.Clone(a.Registers), slices.Clone(a.Network)
	a.Rows = slices.Clone(a.Rows)
	for i := range a.Rows {
		a.Rows[i].Settings, a.Rows[i].Secrets = slices.Clone(a.Rows[i].Settings), slices.Clone(a.Rows[i].Secrets)
	}
	return r
}

func (v *view) Review(ctx context.Context, spec, index string) (pm.Review, error) {
	leave, err := v.enter(ctx)
	if err != nil {
		return pm.Review{}, err
	}
	defer leave()
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	r, err := v.f.review(spec, index)
	return cloneReview(r), err
}

// review is called with f.mu held.
func (f *Fake) review(spec, index string) (pm.Review, error) {
	if _, _, ok := operations.IndexSpec(spec); !ok && !strings.HasPrefix(spec, "oci://") {
		return pm.Review{}, operations.ErrUsage
	}
	if r, ok := f.reviews[spec]; ok {
		if a := f.added(r.ID); a != nil {
			r.Installed = a.Digest
		}
		return r, nil
	}
	in, err := f.at(spec, "")
	if err != nil {
		if errors.Is(err, operations.ErrRefused) {
			err = operations.ErrUnreachable
		}
		return pm.Review{}, err
	}
	a := operations.Added{ID: in.ID, Version: in.Version, Digest: in.Digest, Runtimes: in.Runtimes, Index: index}
	for _, row := range in.Rows {
		a.Rows = append(a.Rows, operations.AddedRow{ID: operations.Group(in.ID) + ":" + row.ID, Plugin: row.Plugin})
	}
	return pm.Review{ID: in.ID, Version: in.Version, Digest: in.Digest, Added: a, Index: index, Installed: f.has[in.ID].Digest}, nil
}

func actID(id string) bool {
	if len(id) != 64 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func settingName(s string) bool { return s != "" && actText(s) }

func actText(s string) bool {
	return len(s) <= 512 && utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl)
}

func getForm(a pm.Ask) (pm.Ask, error) {
	if !actID(a.ID) || len(a.Rows) > 64 || len(a.Settings) > 64 || a.Do != pm.Configure && (len(a.Settings) != 0 || a.On) {
		return a, operations.ErrUsage
	}
	for _, s := range append([]string{a.Do, a.Spec, a.Index, a.Digest, a.Target, a.Undoes}, a.Rows...) {
		if !actText(s) {
			return a, operations.ErrUsage
		}
	}
	if len(a.Rows) == 0 {
		a.Rows = nil
	} else {
		a.Rows = slices.Clone(a.Rows)
		slices.Sort(a.Rows)
		for _, id := range a.Rows {
			if id == "" {
				return a, operations.ErrUsage
			}
		}
	}
	noInstall := a.Spec == "" && a.Index == "" && a.Digest == ""
	switch {
	case a.Undoes != "":
		if actID(a.Undoes) && a.Do == "" && noInstall && a.Target == "" && len(a.Rows) == 0 {
			return a, nil
		}
	case a.Do == pm.Install:
		if a.Spec != "" && a.Digest != "" && a.Target == "" && len(a.Rows) == 0 {
			return a, nil
		}
	case a.Do == pm.Enable || a.Do == pm.Disable:
		if noInstall && a.Target == "" && len(a.Rows) > 0 {
			return a, nil
		}
	case a.Do == pm.Remove:
		if noInstall && a.Target != "" && len(a.Rows) == 0 {
			return a, nil
		}
	case a.Do == pm.Configure:
		if noInstall && a.Target == "" && len(a.Rows) == 0 && len(a.Settings) != 0 {
			return settingsForm(a)
		}
	}
	return a, operations.ErrUsage
}

func (v *view) Start(ctx context.Context, a pm.Ask) (pm.Act, error) {
	leave, err := v.enter(ctx)
	if err != nil {
		return pm.Act{}, err
	}
	defer leave()
	a, err = getForm(a)
	if err != nil {
		return pm.Act{}, err
	}
	var fields []string
	rows := a.Rows
	if a.Do == pm.Configure {
		rows, fields = changedFields(a.Settings)
		if len(strings.Join(fields, ", ")) > 32<<10 {
			return pm.Act{}, operations.ErrUsage
		}
	}
	data, err := json.Marshal(a)
	if err != nil {
		return pm.Act{}, operations.ErrUsage
	}
	form := v.f.formDigest(data)
	who, _ := identities.FromContext(ctx)
	secretsWrite := false
	if a.Do == pm.Configure || a.Undoes != "" {
		if authz := v.authz.Get(); authz != nil {
			secretsWrite = (*authz).Check(ctx, who.Subject(), tenants.SecretsWrite) == nil
		}
	}
	f := v.f
	f.mu.Lock()
	if r := f.acts[a.ID]; r != nil {
		if r.By != who.Subject() || r.form != form {
			f.mu.Unlock()
			return pm.Act{}, operations.ErrUsage
		}
		out := f.answer(r)
		f.mu.Unlock()
		return out, nil
	}
	now := time.Now().UTC()
	out := pm.Act{ID: a.ID, Do: a.Do, Target: a.Target, Spec: a.Spec, Index: a.Index, Digest: a.Digest,
		By: who.Subject(), Rows: rows, Fields: fields, Undoes: a.Undoes, On: a.On, At: now, Stages: []pm.Stage{{Name: pm.StageAsked, At: now}}}
	r := &actRecord{settings: a.Settings, form: form, person: !identities.IsSiteOperator(who), secretsWrite: secretsWrite, Act: cloneAct(out)}
	f.acts[a.ID], f.order = r, append(f.order, a.ID)
	f.pending = append(f.pending, r)
	select {
	case f.wake <- struct{}{}:
	default:
	}
	f.mu.Unlock()
	return out, nil
}

func (f *Fake) formDigest(data []byte) (sum [sha256.Size]byte) {
	f.formKey.Do(func() { _, _ = rand.Read(f.formSalt[:]) })
	h := hmac.New(sha256.New, f.formSalt[:])
	_, _ = h.Write(data)
	_ = h.Sum(sum[:0])
	return sum
}

func cloneAct(a pm.Act) pm.Act {
	a.Rows, a.Stages, a.Restarted = slices.Clone(a.Rows), slices.Clone(a.Stages), slices.Clone(a.Restarted)
	a.Fields = slices.Clone(a.Fields)
	return a
}

func (v *view) Act(ctx context.Context, id string) (pm.Act, error) {
	leave, err := v.enter(ctx)
	if err != nil {
		return pm.Act{}, err
	}
	defer leave()
	if !actID(id) {
		return pm.Act{}, operations.ErrUsage
	}
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	if r := v.f.acts[id]; r != nil && time.Since(r.At) < pm.ActsKept {
		return v.f.answer(r), nil
	}
	return pm.Act{}, pm.ErrNoAct
}

func (v *view) Acts(ctx context.Context, next string) (pm.Page, error) {
	leave, err := v.enter(ctx)
	if err != nil {
		return pm.Page{}, err
	}
	defer leave()
	f := v.f
	f.mu.Lock()
	defer f.mu.Unlock()
	before := len(f.order)
	if next != "" {
		if !actID(next) {
			return pm.Page{}, operations.ErrUsage
		}
		before = slices.Index(f.order, next)
		if before < 0 || time.Since(f.acts[next].At) >= pm.ActsKept {
			return pm.Page{}, pm.ErrNoAct
		}
	}
	p := pm.Page{Acts: []pm.Act{}}
	for i := before - 1; i >= 0; i-- {
		r := f.acts[f.order[i]]
		if time.Since(r.At) >= pm.ActsKept {
			continue
		}
		if len(p.Acts) == actPageSize {
			p.Next = p.Acts[actPageSize-1].ID
			break
		}
		p.Acts = append(p.Acts, f.answer(r))
	}
	return p, nil
}

// answer computes the undo that is applicable to the current site. f.mu is held.
func (f *Fake) answer(r *actRecord) pm.Act {
	a := cloneAct(r.Act)
	a.Undo = f.undo(r, "")
	return a
}

func (f *Fake) undo(r *actRecord, except string) string {
	if r == nil || r.End != pm.EndPassed || r.Undone != "" || time.Since(r.At) >= pm.ActsKept {
		return ""
	}
	for _, id := range slices.Backward(f.order) {
		if id == r.ID {
			break
		}
		other := f.acts[id]
		if id != except && (other.Undoes == r.ID && other.End == "" || other.Target == r.Target && r.Do != pm.Configure) {
			return ""
		}
	}
	if r.Do == pm.Configure {
		if added := f.added(r.Target); added != nil && (added.Why != "" || r.Digest != added.Digest) {
			return ""
		}
		return f.undoSettings(r)
	}
	added := f.added(r.Target)
	if added == nil || r.Digest != "" && r.Digest != added.Digest {
		return ""
	}
	switch r.Do {
	case pm.Install:
		if !slices.ContainsFunc(added.Rows, func(row operations.AddedRow) bool { return f.on(row) }) {
			return pm.Remove
		}
	case pm.Enable, pm.Disable:
		for _, id := range r.Rows {
			i := slices.IndexFunc(added.Rows, func(row operations.AddedRow) bool { return row.ID == id })
			if i < 0 || f.on(added.Rows[i]) != (r.Do == pm.Enable) {
				return ""
			}
		}
		if r.Do == pm.Enable {
			return pm.Disable
		}
		return pm.Enable
	}
	return ""
}

func (f *Fake) added(id string) *operations.Added {
	i := slices.IndexFunc(f.site.Added, func(a operations.Added) bool { return a.ID == id })
	if i < 0 {
		return nil
	}
	return &f.site.Added[i]
}

func (f *Fake) on(row operations.AddedRow) bool {
	if r, ok := f.rows[row.ID]; ok {
		return r.State == kernel.Active
	}
	return row.Enabled
}

func (f *Fake) stage(ctx context.Context, r *actRecord, name string) string {
	f.mu.Lock()
	if name != pm.StageAsked {
		r.Stages = append(r.Stages, pm.Stage{Name: name, At: time.Now().UTC()})
	}
	h := f.holds[r.ID]
	if h.stage == name {
		delete(f.holds, r.ID)
	}
	f.mu.Unlock()
	if h.stage == name {
		close(h.reached)
		select {
		case end := <-h.end:
			if end != "" {
				return end
			}
		case <-ctx.Done():
		}
	}
	if ctx.Err() != nil {
		return pm.EndInterrupted
	}
	return ""
}

func (f *Fake) workActs(ctx context.Context) error {
	for {
		f.mu.Lock()
		if len(f.pending) > 0 {
			r := f.pending[0]
			f.pending[0] = nil
			f.pending = f.pending[1:]
			f.mu.Unlock()
			f.runAct(ctx, r)
			continue
		}
		f.mu.Unlock()
		select {
		case <-f.wake:
		case <-ctx.Done():
			return nil
		}
	}
}

func (f *Fake) runAct(ctx context.Context, r *actRecord) {
	if end := f.stage(ctx, r, pm.StageAsked); end != "" {
		f.closeAct(ctx, r, end, nil, nil, 0)
		return
	}
	f.mu.Lock()
	apply, err := f.planAct(r)
	r.settings = nil
	f.mu.Unlock()
	if err != nil {
		end := pm.EndRefused
		if errors.Is(err, operations.ErrLayer) {
			end = pm.EndGit
		}
		f.closeAct(ctx, r, end, err, nil, 0)
		return
	}
	stages := []string{operations.StageWritten}
	if r.Do == pm.Install {
		stages = append([]string{operations.StageFetched, operations.StageVerified, operations.StageFits}, stages...)
	}
	for _, stage := range stages {
		if end := f.stage(ctx, r, stage); end != "" {
			f.closeAct(ctx, r, end, nil, apply, 0)
			return
		}
	}
	command := map[string]string{pm.Install: reload.CommandInstall, pm.Enable: reload.CommandEnable, pm.Disable: reload.CommandDisable, pm.Remove: reload.CommandRemove,
		pm.Configure: "plugin configure"}[r.Do]
	id, err := f.Queue.Submit(ctx, reload.Op{Source: reload.SourcePrefix + command, Actor: r.By})
	if err != nil {
		f.closeAct(ctx, r, pm.EndRefused, err, nil, 0)
		return
	}
	if end := f.stage(ctx, r, operations.StageSubmitted); end != "" {
		f.closeAct(ctx, r, end, nil, apply, id)
		return
	}
	result, err := f.Queue.Await(ctx, id)
	end := pm.EndUnknown
	switch {
	case ctx.Err() != nil:
		end = pm.EndInterrupted
	case err == nil && result.Status == reload.Passed:
		end = pm.EndPassed
	case err == nil && (result.Status == reload.RolledBack || result.Status == reload.Rejected):
		end = pm.EndUndone
		if scripted := f.stage(ctx, r, operations.StageRestored); scripted != "" {
			end = scripted
		}
	}
	if err == nil {
		err = result.Err
	}
	if end == pm.EndPassed {
		f.mu.Lock()
		for _, row := range result.Applied {
			if row.Outcome == loader.Restarted {
				r.Restarted = append(r.Restarted, row.ID)
			}
		}
		f.mu.Unlock()
	}
	f.closeAct(ctx, r, end, err, apply, id)
}

func (f *Fake) closeAct(ctx context.Context, r *actRecord, end string, err error, apply func(), id reload.ID) {
	f.mu.Lock()
	r.End, r.Ended = end, time.Now().UTC()
	if e := pm.Failure(err); e != nil {
		if len(e.Causes) > 0 {
			r.Cause = e.Causes[len(e.Causes)-1]
		}
		if r.Do == pm.Configure {
			e.Text = settingsSays(r.Cause, err)
		} else if r.Cause == wire.CauseUnreachable {
			e.Text = operations.ErrUnreachable.Error()
		}
		r.Says = strings.Map(func(c rune) rune {
			if unicode.IsControl(c) {
				return -1
			}
			return c
		}, e.Text)
		if len(r.Says) > 2048 {
			end := 2048
			for !utf8.RuneStart(r.Says[end]) {
				end--
			}
			r.Says = r.Says[:end]
		}
	}
	if r.Cause == "" {
		switch end {
		case pm.EndRefused, pm.EndGit:
			r.Cause = end
		case pm.EndUndone:
			r.Cause = wire.CauseVerdict
		case pm.EndUnknown, pm.EndInterrupted:
			r.Cause = wire.CauseUnknown
		}
	}
	if end == pm.EndPassed && apply != nil {
		apply()
		if prev := f.acts[r.Undoes]; prev != nil {
			prev.Undone = r.ID
		}
	}
	r.settings = nil // an act interrupted before planning also keeps no input
	delete(f.holds, r.ID)
	object := cmp.Or(r.Target, r.Spec, r.Undoes)
	if object == "" && len(r.Rows) > 0 {
		object = r.Rows[0]
	}
	detail := map[string]string{"act": r.ID, "outcome": end, "digest": r.Digest}
	if len(r.Fields) != 0 {
		detail["fields"] = strings.Join(r.Fields, ", ")
	}
	f.records = append(f.records, audit.Record{Actor: r.By, Action: cmp.Or(r.Do, "plugin.undo"), Object: object, Detail: detail})
	ch := pm.Change{Operation: r.Do, Target: r.Target, Outcome: end, Digest: r.Digest, ID: id}
	f.mu.Unlock()
	if end == pm.EndPassed {
		_ = f.changed.Emit(ctx, kernel.Unscoped, ch)
	}
}

// planAct names and checks what one change would do. f.mu is held.
func (f *Fake) planAct(r *actRecord) (func(), error) {
	if r.Undoes != "" {
		prev := f.acts[r.Undoes]
		if prev != nil {
			r.Target, r.Digest, r.Title, r.Version = prev.Target, prev.Digest, prev.Title, prev.Version
		}
		if r.Do = f.undo(prev, r.ID); r.Do == "" {
			return nil, refused("the act cannot be undone")
		}
		if r.Do != pm.Remove {
			r.Rows = slices.Clone(prev.Rows)
		}
		if r.Do == pm.Configure {
			r.Fields = slices.Clone(prev.Fields)
		}
	}
	switch r.Do {
	case pm.Configure:
		return f.planConfigure(r)
	case pm.Install:
		if !strings.HasPrefix(r.Digest, "sha256:") || !actID(strings.TrimPrefix(r.Digest, "sha256:")) {
			return nil, operations.ErrUsage
		}
		review, err := f.review(r.Spec, r.Index)
		if err != nil {
			return nil, err
		}
		r.Target, r.Title, r.Version = review.ID, review.Added.Title, review.Version
		if review.Digest != r.Digest {
			return nil, refused("the digest has changed")
		}
		if len(review.Stops) > 0 {
			return nil, &review.Stops[0]
		}
		if f.added(r.Target) != nil || f.has[r.Target].ID != "" {
			return nil, &operations.Stop{Cause: operations.StopInstalled, Reason: "the plugin is already installed"}
		}
		return func() {
			a := cloneReview(review).Added
			a.ID, a.Digest, a.Version = r.Target, r.Digest, r.Version
			for i := range a.Rows {
				a.Rows[i].Enabled = false
				f.setEnabled(a.Rows[i], a.ID, false)
			}
			f.has[a.ID] = operations.Locked{ID: a.ID, Digest: a.Digest}
			f.site.Added = append(slices.Clone(f.site.Added), a)
			slices.SortFunc(f.site.Added, func(a, b operations.Added) int { return cmp.Compare(a.ID, b.ID) })
		}, nil
	case pm.Remove:
		if a := f.added(r.Target); a != nil && !a.Bundle {
			r.Digest, r.Title, r.Version = a.Digest, a.Title, a.Version
			if slices.ContainsFunc(a.Rows, func(row operations.AddedRow) bool { return row.EnabledBy.Above() || row.ConfigBy.Above() }) {
				return nil, operations.ErrLayer
			}
			return func() {
				delete(f.has, r.Target)
				maps.DeleteFunc(f.settings, func(_ string, row operations.RowSettings) bool { return row.Added == r.Target })
				maps.DeleteFunc(f.rows, func(_ string, row plugininventory.Row) bool { return row.Origin == r.Target })
				f.site.Mounted = slices.DeleteFunc(slices.Clone(f.site.Mounted), func(row plugininventory.Row) bool { return row.Origin == r.Target })
				f.site.Added = slices.DeleteFunc(slices.Clone(f.site.Added), func(a operations.Added) bool { return a.ID == r.Target })
			}, nil
		}
		return nil, operations.ErrNotAdded
	default:
		return f.planRows(r)
	}
}

func (f *Fake) planRows(r *actRecord) (func(), error) {
	var added *operations.Added
	var plugin string
	var detached []operations.AddedRow
	for n, id := range r.Rows {
		if n > 0 && id == r.Rows[n-1] {
			return nil, operations.ErrUsage
		}
		var found *operations.Added
		var p string
		for i := range f.site.Added {
			if at := slices.IndexFunc(f.site.Added[i].Rows, func(row operations.AddedRow) bool { return row.ID == id }); at >= 0 {
				found = &f.site.Added[i]
				p = found.Rows[at].Plugin
				if found.Rows[at].EnabledBy.Above() {
					r.Target = found.ID
					return nil, operations.ErrLayer
				}
				break
			}
		}
		if found == nil {
			row, exists := f.rows[id]
			if exists && row.Plugin == "aiops/plugin-manager" && r.Do == pm.Disable {
				return nil, refused("%s is the plugin manager itself", id)
			}
			if exists && !r.person {
				detached, p = append(detached, operations.AddedRow{ID: id, Plugin: row.Plugin}), row.Plugin
			} else {
				return nil, operations.ErrNotAdded
			}
		}
		if n > 0 && (added != found || plugin == "" || plugin != p) {
			return nil, refused("the rows are of different plugins")
		}
		added, plugin = found, p
	}
	if added != nil {
		r.Target, r.Digest, r.Title, r.Version = added.ID, added.Digest, added.Title, added.Version
		if r.person && r.Do == pm.Enable && (slices.Contains(added.Registers, "identities") || slices.Contains(added.Registers, "chatSurfaces")) {
			return nil, operations.ErrTwoPeople
		}
	}
	return func() {
		on := r.Do == pm.Enable
		f.site.Added = slices.Clone(f.site.Added)
		if a := f.added(r.Target); a != nil {
			a.Rows = slices.Clone(a.Rows)
			for i, row := range a.Rows {
				if slices.Contains(r.Rows, row.ID) {
					a.Rows[i].Enabled = on
					f.setEnabled(row, r.Target, on)
				}
			}
		}
		for _, row := range detached {
			f.setEnabled(row, "", on)
		}
	}, nil
}

func (f *Fake) setEnabled(row operations.AddedRow, origin string, on bool) {
	f.setSettingsEnabled(row.ID, on)
	x, ok := f.rows[row.ID]
	if !ok {
		x = plugininventory.Row{ID: row.ID, Plugin: row.Plugin, Origin: origin}
	}
	x.State = kernel.Pending
	if on {
		x.State = kernel.Active
	}
	f.rows[row.ID] = x
	if origin != "" {
		f.site.Mounted = slices.DeleteFunc(slices.Clone(f.site.Mounted), func(row plugininventory.Row) bool { return row.ID == x.ID })
		if on {
			f.site.Mounted = append(f.site.Mounted, x.Clone())
		}
	}
}

func (f *Fake) setSettingsEnabled(id string, on bool) {
	if s, ok := f.settings[id]; ok {
		s.Enabled = on
		f.settings[id] = s
	}
}

var _ pm.Manager = (*view)(nil)
