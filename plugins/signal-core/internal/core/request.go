// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

const (
	callTime = 10 * time.Second // of one request, its body included
	gateTime = time.Second      // ADR-066 decision 7
	soon     = time.Second      // the Retry-After of an empty bucket
	later    = time.Minute      // and of a tenant that has too much waiting or stored
	jobTries = 1000             // of a job, which fails only while its stores or the row are away
)

// refusal is an answer that takes nothing.
type refusal struct {
	code  int
	says  string
	after time.Duration // of a busy answer
}

func (r *refusal) Error() string { return r.says }

// receive answers the requests of one route. What it logs has no part of the request: the path may
// hold a token, and the payload is the customer's.
func (r *row) receive(name string, route signals.Route) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		began := time.Now()
		ctx, cancel := context.WithTimeout(req.Context(), callTime)
		defer cancel()
		_ = http.NewResponseController(w).SetReadDeadline(began.Add(callTime))
		out, path, err := r.take(ctx, w, req, name, route)
		var no *refusal
		if err != nil && !errors.As(err, &no) {
			if req.Context().Err() == nil {
				r.log.WarnContext(ctx, "a payload cannot be taken now", "row", path, "family", route.Family, "error", err)
			}
			no = &refusal{code: http.StatusServiceUnavailable, says: "the payload cannot be taken now", after: soon}
		}
		if no != nil {
			if no.after > 0 {
				w.Header().Set("Retry-After", strconv.Itoa(int(no.after/time.Second)))
			}
			if no.code == http.StatusUnauthorized {
				w.Header().Set("WWW-Authenticate", "Bearer")
			}
			http.Error(w, no.says, no.code)
			return
		}
		r.acked.Record(ctx, time.Since(began).Seconds(), path)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
}

// taken is the acknowledgement.
type taken struct {
	ID        string `json:"id"`        // of the group
	Duplicate bool   `json:"duplicate"` // it was taken before, and nothing is written
}

// take is the way of a request to its one write: whose it is, that it is signed, the admission,
// and the payload with its job. path is the row as it is known by then.
//
// ponytail: up to four short reads of the database come before the write. Keep the token, the
// record and the limits of a tenant for some seconds when the p99 of the acknowledgement needs it.
func (r *row) take(ctx context.Context, w http.ResponseWriter, req *http.Request, name string, route signals.Route) (out taken, path string, err error) {
	path = name
	leave, ok := r.act.Enter()
	if !ok {
		return out, path, errors.New("the row unloads")
	}
	defer leave()
	unknown := &refusal{code: http.StatusUnauthorized, says: "the request has no token that is taken here"}
	tenant, hash, ok := signals.Credential(req)
	if !ok {
		return out, path, unknown
	}
	h, err := r.mint.Mint(tenant)
	if err != nil {
		return out, path, err
	}
	ctx = tenants.With(ctx, h)
	if err := r.db.InTx(ctx, func(tx sql.Tx) error { _, err := sql.Exec(ctx, tx, findToken, ofHash{hash}); return err }); errors.Is(err, sql.ErrNotFound) {
		return out, path, unknown
	} else if err != nil {
		return out, path, err
	}
	// The tenant is proven here, and nothing was said of it before.
	if t, err := r.dir.Record(ctx); errors.Is(err, tenants.ErrNotFound) || err == nil && t.Status != tenants.StatusActive {
		return out, path, &refusal{code: http.StatusForbidden, says: "the tenant takes no signals"}
	} else if err != nil {
		return out, path, err
	}
	e, err := r.table.Lookup(ctx, name)
	switch {
	case errors.Is(err, tenants.ErrDisabled):
		return out, path, &refusal{code: http.StatusNotFound, says: "the tenant has no such sender"}
	case err != nil:
		return out, path, err
	}
	path = e.Value.path
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, signals.MaxBody))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		return out, path, &refusal{code: http.StatusRequestEntityTooLarge, says: "the payload is above 1 MiB: have the sender cap it"}
	case err != nil:
		return out, path, &refusal{code: http.StatusBadRequest, says: "the payload did not arrive"}
	}
	if err := r.signed(ctx, req, route, path, body); err != nil {
		return out, path, err
	}
	limits, err := r.limits(ctx)
	if err != nil {
		return out, path, err
	}
	wait, err := r.admit(ctx, limits, signals.Admission{Row: path, Family: route.Family, Bytes: len(body)})
	if err == nil && wait == 0 {
		out, wait, err = r.keep(ctx, limits, groupRow{Row: path, Name: name, Suffix: route.Suffix, Family: route.Family, Body: body})
	}
	if err == nil && wait > 0 {
		r.shed.Record(ctx, 1, path)
		return out, path, &refusal{code: route.BusyCode(), says: "too much at once: send it again later", after: wait}
	}
	return out, path, err
}

// SecretName is the name of the secret under which the sender of a route signs for a tenant, in
// the scope of the row: "signing-key." and the path of the route with dots.
func SecretName(row, suffix string) string {
	return "signing-key." + strings.Trim(row+"."+suffix, ".")
}

// signed checks the signature that the route asks for. A tenant with no secret gets nobody in.
func (r *row) signed(ctx context.Context, req *http.Request, route signals.Route, path string, body []byte) error {
	s, asked := route.Auth.Signature()
	if !asked {
		return nil
	}
	key, err := r.secrets.Get(ctx, SecretName(path, route.Suffix))
	if err != nil && !errors.Is(err, secrets.ErrNotFound) {
		return err
	}
	if s.Verify(key, req.Header, body, r.clk.Now()) != nil {
		return &refusal{code: http.StatusUnauthorized, says: "the request is not signed by the sender, or not now"}
	}
	return nil
}

// limits are those of the tenant, and for what they do not say those of the row.
func (r *row) limits(ctx context.Context) (Limits, error) {
	of, err := r.dir.Limits(ctx)
	if err != nil {
		return Limits{}, err
	}
	l := r.cfg.Limits
	for name, to := range map[string]*int64{"perSecond": &l.PerSecond, "burst": &l.Burst, "bytesPerSecond": &l.BytesPerSecond, "bytesBurst": &l.BytesBurst, "waiting": &l.Waiting, "bytesPerDay": &l.BytesPerDay} {
		if n, said := of.Ingest[name]; said {
			*to = n
		}
	}
	return l, l.check()
}

// admit asks the bucket of this replica, in requests and in bytes, and then the listeners of
// signal/admit. It returns how long the sender should wait, 0 for a request that is admitted.
// Nothing is written.
func (r *row) admit(ctx context.Context, l Limits, a signals.Admission) (time.Duration, error) {
	for _, b := range []struct {
		name string
		rate limiter.Rate
		n    int64
	}{{"signal-core/requests", limiter.Rate{Limit: l.PerSecond, Per: time.Second, Burst: l.Burst}, 1},
		{"signal-core/bytes", limiter.Rate{Limit: l.BytesPerSecond, Per: time.Second, Burst: l.BytesBurst}, int64(max(a.Bytes, 1))}} {
		if ok, err := r.limiter.Allow(ctx, b.name, b.rate, b.n); err != nil {
			return 0, err
		} else if !ok {
			return soon, nil
		}
	}
	aud, err := r.dir.Audience(ctx)
	if err != nil {
		return 0, err
	}
	within, cancel := context.WithTimeout(ctx, gateTime)
	defer cancel()
	if r.gate.Check(within, aud, a).Verdict != signals.Allow {
		return soon, ctx.Err()
	}
	return 0, nil
}

// errFull rolls the write of a payload back that does not fit into the day.
var errFull = errors.New("signal-core: the tenant has stored what it may in a day")

// keep writes the payload with its job, in one transaction. One that is there already is a repeat
// of the same delivery, for which nothing is written, or after Config.Repeat the sender's word that
// nothing has changed, which is read again. It returns how long to wait where too much is there.
//
// A group that waits has a job that will see it. One that was not read yet has it, and a job that is
// about to end finds at its end that the payload came again (endGroup). One that was read gets a new
// job with no key, since the queue may count the last one as running after its end was committed.
func (r *row) keep(ctx context.Context, l Limits, g groupRow) (out taken, wait time.Duration, err error) {
	sum := sha256.Sum256(g.Body)
	g.Sum, g.Received, g.Status = hex.EncodeToString(sum[:]), r.clk.Now(), waiting
	g.ID, g.Heard = digest(g.Row, g.Suffix, g.Sum), g.Received
	out.ID = g.ID
	err = r.db.InTx(ctx, func(tx sql.Tx) error {
		old, err := sql.Exec(ctx, tx, headGroup, ofID{g.ID})
		there := err == nil
		switch {
		case err != nil && !errors.Is(err, sql.ErrNotFound):
			return err
		case there && g.Received.Sub(old.Received) < r.cfg.Repeat:
			out.Duplicate = true
			return nil
		}
		// A group that still waits after an hour is one of a row that is away or fails, and does not
		// hold up the others.
		if n, err := sql.Exec(ctx, tx, countGroup, inState{waiting, g.Received.Add(-time.Hour)}); err != nil {
			return err
		} else if n >= l.Waiting {
			wait = later
			return nil
		}
		job := jobs.Job{Kind: kindIngest, Payload: []byte(g.ID), Unique: g.ID, MaxAttempts: jobTries} // one, however often it comes
		if there {
			var was groupWaits
			if err = r.spend(ctx, tx, l, g.Received, 0); err == nil {
				was, err = sql.Exec(ctx, tx, againGroup, g)
			}
			if was.Status != waiting && err == nil {
				job.Unique = "" // a group that was read gets a new job of its own
				_, err = sql.Exec(ctx, tx, waitGroup, groupWaits{g.ID, waiting, g.Received})
			}
		} else if err = r.spend(ctx, tx, l, g.Received, len(g.Body)); err == nil {
			var was groupRead
			was, err = sql.Exec(ctx, tx, putGroup, g)
			if err == nil && (was.Doc != "{}" || was.Reason != "") {
				job.Unique = "" // another request got here first and its job ended
			}
		}
		if err == nil {
			_, err = r.jobs.EnqueueTx(tx, job)
		}
		return err
	})
	if errors.Is(err, errFull) {
		return out, later, nil
	}
	return out, wait, err
}

// spend counts n bytes into the day of now. The first payload of a day asks for the job that drops
// what is too old by then.
func (r *row) spend(ctx context.Context, tx sql.Tx, l Limits, now time.Time, n int) error {
	day := now.UTC().Format(time.DateOnly)
	if _, err := sql.Exec(ctx, tx, getDay, ofDay{day}); errors.Is(err, sql.ErrNotFound) {
		if _, err := r.jobs.EnqueueTx(tx, jobs.Job{Kind: kindExpire, Unique: day, RunAt: now.Add(r.cfg.Keep + 24*time.Hour), MaxAttempts: jobTries}); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if _, err := sql.Exec(ctx, tx, boundDay, dayBound{day, l.BytesPerDay}); err != nil {
		return err
	}
	_, err := sql.Exec(ctx, tx, spendDay, dayBytes{day, int64(n)})
	if errors.Is(err, sql.ErrGuardNotHeld) {
		return errFull
	}
	return err
}
