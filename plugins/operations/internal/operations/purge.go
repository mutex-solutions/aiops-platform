// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"time"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// Purge is plugin purge (ADR-042; ADR-061 decision 86): it asks the process that runs the
// profile to drop the durable data of a scope, once, and waits for its one answer under the
// write lock, so that no other command changes the profile meanwhile. It is no write of the
// home: it takes no snapshot, restores none and creates no home.
func (l Library) Purge(ctx context.Context, r def.PurgeRequest) (def.Purged, error) {
	if err := def.PurgeForm(r); err != nil {
		return def.Purged{}, err
	}
	h, err := l.home(r.Home)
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
	unlock, err := h.lock(ctx, "plugin purge "+r.Scope)
	if err != nil {
		return def.Purged{}, err
	}
	defer unlock()
	if !running(h.Dir, r.Profile) {
		return def.Purged{}, none
	}
	sock, err := socketOf(h.Dir)
	if err != nil {
		return def.Purged{}, err
	}
	q := Request{ConnectWait: r.ConnectWait, Wait: r.Wait}.bounded()
	s := &session{r: q, o: Outcome{Socket: sock}, until: time.Now().Add(q.Wait)}
	return s.purge(ctx, r.Scope)
}

// purge sends the request purge of scope and reads its answer. It never sends a second: once
// a connection stands, an end with no answer leaves the outcome unknown.
func (s *session) purge(ctx context.Context, scope string) (def.Purged, error) {
	conn, err := s.dial(ctx, false)
	switch {
	case ctx.Err() != nil:
		if err == nil {
			_ = conn.Close()
		}
		return def.Purged{}, ctx.Err()
	case err != nil:
		return def.Purged{}, refused("%s did not answer within %s: nothing was purged of %s", s.o.Socket, s.r.ConnectWait, scope)
	}
	defer conn.Close()
	_ = conn.SetWriteDeadline(s.until)
	// A refusal may close the connection before the request is written; its line is still
	// read below.
	_, _ = conn.Write(reload.Line(reload.Request{V: reload.WireVersion, Op: reload.OpPurge, Scope: scope}))
	line, err := s.line(ctx, conn, bufio.NewReader(conn))
	if err != nil {
		return def.Purged{}, errors.Join(def.NotPurged(scope, def.VerdictUnknown+": no answer came: "+err.Error()), ctx.Err())
	}
	reply, err := reload.DecodeReply(line)
	if err != nil {
		return def.Purged{}, def.NotPurged(scope, fmt.Sprintf("%s: an answer of another form: %q", def.VerdictUnknown, line))
	}
	return def.PurgeAnswer(scope, reply)
}
