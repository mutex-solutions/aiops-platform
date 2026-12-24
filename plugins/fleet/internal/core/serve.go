// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// contact is what one call of an agent says of it.
type contact struct {
	at      time.Time
	heard   bool              // it polled or registered: local is what it reports
	local   map[string]string // as fleet.Reported gives it
	name    string            // "" for none
	config  *fleet.ConfigStatus
	of      string // the hash that config is about, and with no config the last outcome
	loaded  []byte // nil for none
	stopped bool   // it said that it stops, after the rest
}

// keep writes c for the agent and returns its row. It fails with ErrNotFound and ErrRevoked, and
// the transaction with it.
func (r *row) keep(ctx context.Context, tx sql.Tx, id string, c contact) (s status, err error) {
	if c.heard {
		s, err = sql.Exec(ctx, tx, beat, heartbeat{id, c.at, false, encode(c.local), c.local["collector.version"]})
	} else {
		s, err = sql.Exec(ctx, tx, getStatus, ofAgent{id})
	}
	if there, err := absent(err); err != nil {
		return s, err
	} else if !there {
		return s, fmt.Errorf("%w: %s", fleet.ErrNotFound, id)
	}
	if s.State == ended {
		return s, fmt.Errorf("%w: %s", fleet.ErrRevoked, id)
	}
	if c.name != "" {
		if _, err := sql.Exec(ctx, tx, renameAgent, named{id, c.name}); err != nil {
			return s, err
		}
	}
	if c.config == nil && c.of != "" && s.Config != "" {
		c.config = &fleet.ConfigStatus{State: fleet.ConfigState(s.Config), Error: s.Error}
	}
	if c.config != nil {
		if err := r.report(ctx, tx, &s, c); err != nil {
			return s, err
		}
	}
	if c.loaded != nil {
		if err := r.load(ctx, tx, &s, c); err != nil {
			return s, err
		}
	}
	if c.stopped {
		_, err = sql.Exec(ctx, tx, stopAgent, stop{id, true})
	}
	return s, err
}

// report keeps the status of the configuration. An agent sends it again until an answer reaches
// it, so an event is for what differs from the row alone.
func (r *row) report(ctx context.Context, tx sql.Tx, s *status, c contact) error {
	next := reported{s.Agent, string(c.config.State), c.config.Error, c.of}
	if next == (reported{s.Agent, s.Config, s.Error, s.Of}) {
		return nil
	}
	s.Config, s.Error, s.Of = next.Config, next.Error, next.Of
	if _, err := sql.Exec(ctx, tx, putReport, next); err != nil {
		return err
	}
	switch fleet.ConfigState(next.Config) {
	case fleet.ConfigApplied:
		return r.say(tx, fleet.Applied, s.Agent, "hash", next.Of)
	case fleet.ConfigFailed:
		return r.say(tx, fleet.Failed, s.Agent, "hash", next.Of, "error", next.Error)
	}
	return nil
}

// load keeps the configuration that the agent loaded where it is another than the one before.
func (r *row) load(ctx context.Context, tx sql.Tx, s *status, c contact) error {
	sum := sha256.Sum256(c.loaded)
	hash := hex.EncodeToString(sum[:])
	if hash == s.Loaded {
		return nil
	}
	s.Loaded = hash
	if _, err := sql.Exec(ctx, tx, putLoaded, loadedNow{s.Agent, hash}); err != nil {
		return err
	}
	if _, err := sql.Exec(ctx, tx, putEffective, effective{s.Agent, c.at, c.loaded}); err != nil {
		return err
	}
	kept, err := sql.ExecList(ctx, tx, listLoadedAt, ofAgent{s.Agent})
	if err != nil {
		return err
	}
	for _, old := range kept[min(history, len(kept)):] {
		if _, err := sql.Exec(ctx, tx, dropEffective, old); err != nil {
			return err
		}
	}
	return nil
}

// published returns the enabled pipelines of the tenant of tx.
func published(ctx context.Context, tx sql.Tx) (out []fleet.Revision, err error) {
	heads, err := sql.ExecList(ctx, tx, listEnabled, enabledIs{true})
	if err != nil {
		return nil, err
	}
	for _, p := range heads {
		doc, err := fleettemplates.ParseDocument([]byte(p.Snapshot))
		if err != nil {
			return nil, fmt.Errorf("fleet: the pipeline %s: %w", p.ID, err)
		}
		out = append(out, fleet.Revision{Pipeline: p.ID, Number: int(p.Current), Document: doc})
	}
	return out, nil
}

// answer is what an agent that has the configuration had is told of the one it is to have.
func answer(had string, c composition) fleet.Served {
	if had == c.Hash {
		return fleet.Served{NotModified: true, Hash: c.Hash}
	}
	return fleet.Served{Hash: c.Hash, Content: c.Content}
}

// Serve implements fleet.Fleet. A poll that changes nothing is the write of the heartbeat, which
// returns the row of the agent, one read by an index, that of the pipelines, and the compare of
// two hashes. The content is read when it differs, and nothing composes under a transaction.
func (v view) Serve(ctx context.Context, q fleet.ServeRequest) (out fleet.Served, err error) {
	h, leave, err := v.r.enter(ctx)
	if err != nil {
		return out, err
	}
	defer leave()
	if q.AgentID == "" || len(q.EffectiveConfig) > fleet.MaxEffective {
		return out, fmt.Errorf("%w: the agent %q with a configuration of %d bytes", fleet.ErrInvalid, q.AgentID, len(q.EffectiveConfig))
	}
	c := contact{at: v.r.now(), heard: true, local: fleet.Reported(q.LocalAttributes), of: fleet.Text(q.Hash), loaded: q.EffectiveConfig}
	if q.Status != nil {
		c.config = &fleet.ConfigStatus{State: fleet.ConfigState(fleet.Text(string(q.Status.State))), Error: fleet.Text(q.Status.Error)}
	}
	composer := v.r.templates.Version(ctx)
	var s status
	var in fleettemplates.Input
	served := false
	if err := v.r.db.InTx(ctx, func(tx sql.Tx) error {
		if s, err = v.r.keep(ctx, tx, q.AgentID, c); err != nil {
			return err
		}
		given, err := attributes(s.Remote)
		if err != nil {
			return err
		}
		all, err := published(ctx, tx)
		if err != nil {
			return err
		}
		in = fleet.InputOf(all, c.local, given, composer)
		key := in.Key()
		if key == s.Key && s.Withheld == "" && q.Hash == s.Hash && q.Hash != "" {
			out, served = fleet.Served{NotModified: true, Hash: s.Hash}, true
			return nil
		}
		stored, err := sql.Exec(ctx, tx, getComposition, ofKey{key})
		if served, err = absent(err); err != nil || !served {
			return err
		}
		out = answer(q.Hash, stored)
		return serve(ctx, tx, s, stored)
	}); err != nil {
		if !errors.Is(err, fleet.ErrNotFound) && !errors.Is(err, fleet.ErrRevoked) {
			c.loaded = nil // the agent sends it again with its next poll
			v.r.hold(ctx, agentOf{h, q.AgentID}, c)
		}
		return fleet.Served{}, err
	}
	if served {
		return out, nil
	}
	made, err := v.r.compose(ctx, in)
	if err != nil {
		if errors.Is(err, kernel.ErrInactive) || ctx.Err() != nil {
			return fleet.Served{}, err
		}
		return v.r.withhold(ctx, s, q.Hash, err)
	}
	if err := v.r.db.InTx(ctx, func(tx sql.Tx) error {
		if err := v.r.reduced(ctx, tx, s, made); err != nil {
			return err
		}
		if _, err := sql.Exec(ctx, tx, putComposition, made); err != nil {
			return err
		}
		return serve(ctx, tx, s, made)
	}); err != nil {
		return fleet.Served{}, err
	}
	return answer(q.Hash, made), nil
}

// serve notes on the row s of an agent that it has c.
func serve(ctx context.Context, tx sql.Tx, s status, c composition) error {
	next := serving{Agent: s.Agent, Hash: c.Hash, Key: c.Key}
	if next == (serving{s.Agent, s.Hash, s.Key, s.Withheld}) {
		return nil
	}
	_, err := sql.Exec(ctx, tx, putServing, next)
	return err
}

// compose composes in, for the templates that are registered now.
func (r *row) compose(ctx context.Context, in fleettemplates.Input) (composition, error) {
	for range 3 {
		names := r.templates.Inventory()
		made, err := r.templates.Compose(ctx, in)
		if err == nil {
			return composition{in.Key(), made.Content, made.Hash, in.Composer, strings.Join(names, " "), r.now()}, nil
		}
		if !errors.Is(err, fleettemplates.ErrStale) {
			return composition{}, err
		}
		in.Composer = r.templates.Version(ctx) // the set changed since the input was made
	}
	return composition{}, fleettemplates.ErrStale
}

// withhold is the answer to an agent for which nothing composes, for the reason why. It keeps
// what it runs: one that says what it has is told that nothing changed, and one that has started,
// and would run nothing with an empty answer, gets what it was served last. The first poll of
// such an agent is an event of the tenant.
func (r *row) withhold(ctx context.Context, s status, had string, why error) (out fleet.Served, err error) {
	reason := fleet.Text(why.Error())
	err = r.db.InTx(ctx, func(tx sql.Tx) error {
		if s.Withheld != reason {
			if _, err := sql.Exec(ctx, tx, putServing, serving{s.Agent, s.Hash, s.Key, reason}); err != nil {
				return err
			}
		}
		if s.Withheld == "" {
			r.log.Warn("no configuration composes for an agent, which keeps what it runs", "agent", s.Agent, "error", why)
			if err := r.say(tx, fleet.Withheld, s.Agent, "error", reason); err != nil {
				return err
			}
		}
		if had != "" {
			out = fleet.Served{NotModified: true, Hash: had}
			return nil
		}
		last, err := sql.Exec(ctx, tx, getComposition, ofKey{s.Key})
		if there, err := absent(err); err != nil || !there {
			return err
		}
		out = fleet.Served{Hash: last.Hash, Content: last.Content}
		return nil
	})
	return out, err
}

// reduced tells the tenant which templates left since what the agent had was composed. It is
// asked where a composition is made for the first time, so agents of one input say it once.
func (r *row) reduced(ctx context.Context, tx sql.Tx, s status, made composition) error {
	if s.Key == "" {
		return nil
	}
	before, err := sql.Exec(ctx, tx, getComposition, ofKey{s.Key})
	if there, err := absent(err); err != nil || !there {
		return err
	}
	now := strings.Fields(made.Templates)
	gone := slices.DeleteFunc(strings.Fields(before.Templates), func(name string) bool { return slices.Contains(now, name) })
	if len(gone) == 0 {
		return nil
	}
	return r.say(tx, fleet.Reduced, made.Key, "templates", strings.Join(gone, " "))
}
