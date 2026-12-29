// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"context"
	"errors"
	"io/fs"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/submit"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
)

// Purge is plugin purge (ADR-042; ADR-061 decision 86). The process that runs the profile drops the
// durable data of a scope: aiopsctl asks its plugin manager, once, and waits for the one answer. In that
// process Purger does it under the write lock, so that no other command changes the profile meanwhile.
// It is no write of the home: it takes no snapshot, restores none and creates no home.
func (l Library) Purge(ctx context.Context, r def.PurgeRequest) (def.Purged, error) {
	if err := def.PurgeForm(r); err != nil {
		return def.Purged{}, err
	}
	h, err := l.home(r.Home, r.Trust)
	if err == nil {
		r.Profile, err = profileOf(h, r.Profile)
	}
	if err != nil {
		return def.Purged{}, err
	}
	none := refused("no process runs %s on %s, and a purge needs the process that holds the stores: nothing was purged of %s", r.Profile, h.Dir, r.Scope)
	if err := h.owned(); errors.Is(err, fs.ErrNotExist) {
		return def.Purged{}, none
	} else if err != nil {
		return def.Purged{}, err
	}
	if r.Purger == nil {
		if !submit.Running(h.Dir, r.Profile) {
			return def.Purged{}, none
		}
		return askPurge(ctx, h, r, none)
	}
	unlock, err := h.lock(ctx, "plugin purge "+r.Scope)
	if err != nil {
		return def.Purged{}, err
	}
	defer unlock()
	p, no := r.Purger(ctx, r.Scope, r.ExternalCleared)
	return def.PurgeAnswer(r.Scope, p, no)
}

// askPurge has the plugin manager make the purge of r. none is the error where the process has ended.
func askPurge(ctx context.Context, h Home, r def.PurgeRequest, none error) (def.Purged, error) {
	key, err := h.siteKey()
	if err != nil {
		return def.Purged{}, err
	}
	got, err := submit.Once(ctx, submit.Ask{Home: h.Dir, Profile: r.Profile, Key: key, Route: "purge", Body: def.PurgeBody(r), ConnectWait: r.ConnectWait, Wait: r.Wait})
	switch {
	case err != nil && got.Kind == submit.Unknown && got.Lost:
		return def.Purged{}, errors.Join(def.NotPurged(r.Scope, def.VerdictUnknown+": no answer came"), err)
	case err != nil:
		return def.Purged{}, err
	case got.Kind == submit.NotRunning:
		return def.Purged{}, none
	case got.Kind == submit.RestartRequired:
		return def.Purged{}, refused("the process that runs %s took no request where %s says (%s): nothing was purged of %s", r.Profile, h.path("run/admin.json"), got.Why, r.Scope)
	case got.Kind != submit.Final:
		return def.Purged{}, def.NotPurged(r.Scope, def.VerdictUnknown+": no answer came: "+got.Why)
	}
	// What the library said in the process says it all; the rest is said here.
	for _, c := range []string{wire.CauseRefused, wire.CauseNotPurged, wire.CauseRequest, wire.CauseBusy} {
		if got.Last.Error.Has(c) {
			return def.Purged{}, pluginmanager.Err(got.Last.Error)
		}
	}
	return def.PurgeAnswer(r.Scope, got.Last.Purged, got.Last.Error)
}
