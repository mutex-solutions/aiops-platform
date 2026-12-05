// SPDX-License-Identifier: Apache-2.0

// Package proxy is the logic of the proxy plugin aiops/remote: the in-process fiber of
// a locked remote plugin, one row per remote instance, which dials its instance over
// mutual TLS, handshakes before the row is ACTIVE, registers the plugin's contributions
// with the dispatchers that serve their definition versions and carries their calls
// (ADR-063 decision 11; ADR-041 decisions 4 to 19). plugins/remote reaches it through New
// alone, from its seam (answer G2-Q4 of the owner answers of 2026-12-05 on group 2, under
// ADR-041 decision 35).
//
// Where the texts leave the way open it reads them so:
//   - The kernel gives no Apply its load deadline, so the proxy cannot reckon four fifths
//     of what is left of it (ADR-041 decision 16). At load the handshake wait is
//     Timings.Handshake from the start of Apply, so the Timings that a distribution
//     passes fit its limits, as the test distribution passes shorter ones; Activate runs
//     under the context of the activation, which the kernel ends at its load deadline,
//     with the end of the reconnect budget as the deadline that the kernel side asks
//     for. On a reconnect Activate has what is left of the reconnect budget.
//   - Each accepted registration is a child fiber of the proxy, an effect of its fiber
//     that holds that one registration with the dispatcher, so that an Unregister, or an
//     entry that a new activation does not take over, unwinds it alone. A dispatcher
//     guards each activation that registers, so each registration has its own breaker.
//   - No value that the proxy injects has a wire form of a callback or of a listen
//     method before the contract of answer G2-Q7 lands, so a callback and a listener
//     Register that the gate admits are answered unknown.
//   - The generation of Activate is a label for logs, and the proxy hears no generation
//     of the composition: it writes the activation id there.
package proxy

import (
	"context"
	crand "crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/kernelside"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// Adapter is one entry of the table of the generated adapters (answer G2-Q14): the
// definition, as Register names it, the key of its registry, and Register, which
// registers the kernel half of the adapter, made on call and effect, under name with the
// registry that c injects.
type Adapter struct {
	Definition string
	Key        kernel.AnyKey
	Register   func(c *kernel.Context, name string, call remote.Invoker, effect uint64) error
}

// Options is what the caller of New passes besides the manifest: the dial of the seam,
// which takes the endpoint that sidecars gave and the files under the home (answers
// G2-Q4 and G2-QC), the construction data of the kernel side (ADR-041 decision 16), the
// table of the adapters and the release that Hello.diagnostics carries.
type Options struct {
	Dial     func(ctx context.Context, endpoint string, files kernelside.Files) (*kernelside.Conn, error)
	Timings  kernelside.Timings
	Adapters []Adapter
	Release  string
}

// replica is the first part of each activation id: 16 bytes that the process draws once,
// the same for every proxy of the process (ADR-041 decision 12; ADR-063 decision 63).
//
//kernelcheck:allow-var the replica of the process, drawn once at its start and never written again (ADR-041 decision 12)
var replica = func() (r [16]byte) { crand.Read(r[:]); return }()

// epochs counts the activations of each proxy row in the process, by plugin id, from 1,
// so that a value built again for a retry or a remount goes on from the last epoch, and
// no id of an earlier activation equals the id of a later one.
//
//kernelcheck:allow-var the count of the activations of each proxy row in the process, which outlives each value (ADR-041 decision 12)
var epochs sync.Map

func nextID(id string) remote.ID {
	n, _ := epochs.LoadOrStore(id, new(atomic.Uint64))
	return remote.ID{Replica: replica, Epoch: n.(*atomic.Uint64).Add(1)}
}

// New returns the value of the remote plugin m, whose plugin.yaml install kept as kept:
// plugin.FromManifest of defined, the value with the entry of aiops/remote, whose need
// of sidecars names the plugin id of m (ADR-047 decision 64), and of the apply of the
// proxy.
func New(defined kernel.Plugin, kept []byte, m plugin.Manifest, set plugin.ContributionSet, o Options) (kernel.Plugin, error) {
	i := slices.IndexFunc(defined.Inject, func(d kernel.Dep) bool { return d.Key() == kernel.NeedKey(sidecars.Key).Key() })
	if i < 0 || o.Dial == nil {
		return kernel.Plugin{}, fmt.Errorf("proxy %s: the defined value needs sidecars, and the proxy a dial", m.ID)
	}
	defined.Inject = slices.Clone(defined.Inject)
	defined.Inject[i] = kernel.NeedWith(sidecars.Key, sidecars.Instances{m.ID})
	t := o.Timings.Resolve()
	return plugin.FromManifest(defined, m, set, func(c *kernel.Context, m plugin.Manifest, cfg *plugin.ManifestConfig) error {
		r := &row{o: o, t: t, m: m, kept: kept, cfg: cfg, entries: map[string]*entry{}, calls: map[uint64]context.CancelFunc{}}
		return r.apply(c)
	})
}

// row is one activation of a proxy row.
type row struct {
	o    Options
	t    kernelside.Timings
	m    plugin.Manifest
	kept []byte
	cfg  *plugin.ManifestConfig

	c     *kernel.Context
	side  sidecars.Sidecars
	gate  launch.HandshakeEntry
	log   *slog.Logger
	files kernelside.Files

	mu      sync.Mutex
	cur     *session                      // the session of the last activation
	entries map[string]*entry             // the registrations, by definition and name
	calls   map[uint64]context.CancelFunc // the calls in flight
	call    uint64

	// The run of the tracked work alone reads and writes these (ADR-041 decision 18).
	wait   time.Duration // the last wait before a dial
	losses []time.Time   // the sessions lost within LossWindow that were not held
}

// session is one connection and its activation.
type session struct {
	conn              *kernelside.Conn
	id                remote.ID
	endpoint, attempt string
	since             time.Time              // Activate was sent
	denied            atomic.Pointer[string] // the denial of the gate's verdict
}

// entry is one registration with a dispatcher: a child fiber, and the session and the
// effect whose calls it carries, which a later activation takes over.
type entry struct {
	r      *row
	fiber  *kernel.Fiber
	conn   *kernelside.Conn
	effect uint64
	epoch  uint64
}

func (r *row) apply(c *kernel.Context) error {
	home, ok := launch.CmdlineKey.Of(c).Flag("home")
	if !ok || home == "" {
		return fmt.Errorf("%s: no home (--home or $AIOPS_HOME), so no files of a dial under <home>/remote (ADR-041 decision 23)", r.m.ID)
	}
	gate, err := launch.RemoteHandshakeKey.Of(c).Entry(r.kept)
	if err != nil {
		return fmt.Errorf("%s: the handshake entry of the gate: %w", r.m.ID, err)
	}
	r.c, r.side, r.gate, r.log = c, sidecars.Key.Of(c), gate, kernel.LoggerKey.Of(c).For(c)
	r.files = kernelside.Files{Plugin: r.m.ID, Key: filepath.Join(home, "remote", "kernel", "key.pem"),
		Cert: filepath.Join(home, "remote", "kernel", "cert.pem"), Pin: filepath.Join(home, "remote", "pins", filepath.FromSlash(r.m.ID), "cert.pem")}
	c.Defer("remote session", r.dispose)
	std, start := c.Std(), time.Now()
	until := start.Add(r.t.Handshake)
	var last *session
	for {
		s, out, err := r.attempt(std, until, start.Add(r.t.Budget))
		switch out {
		case activated:
			c.Go("remote session", r.run)
			return nil
		case refused:
			return err
		case unloading:
			return nil
		case unanswered:
			last = s
		case notReady:
			last = nil
		}
		// A refused dial, and a lookup that finds no line, are tried again inside the
		// handshake wait (ADR-041 decision 18; answer G2-QD).
		if !time.Now().Add(r.t.FirstWait).Before(until) {
			break
		}
		if !sleep(std, r.t.FirstWait) {
			return nil
		}
	}
	r.report(std, last, "load")
	return nil
}

// outcome is the end of an attempt at an activation.
type outcome int

const (
	activated  outcome = iota // Activated came with no error: the activation is ACTIVE
	notReady                  // Endpoint answered ErrNotReady, or its provider has gone: no dial
	unanswered                // the dial or the handshake got no answer, or the session was lost before Activated
	refused                   // a refusal that fails the proxy (ADR-041 decision 18)
	unloading                 // the activation of the proxy ended
)

// attempt makes one activation: Endpoint, the dial and the handshake by until, the end of
// the handshake wait, and Activate by by (ADR-041 decisions 6 to 9, 16 and 28).
func (r *row) attempt(std context.Context, until, by time.Time) (*session, outcome, error) {
	config, err := json.Marshal(r.cfg.Tree())
	if err != nil {
		return &session{}, refused, r.fail("activate", &session{}, err, "the config of "+r.m.ID+" is not JSON")
	}
	ep, err := r.side.Endpoint(r.m.ID)
	switch {
	case std.Err() != nil:
		return nil, unloading, nil
	case err != nil:
		return nil, notReady, err
	}
	s := &session{id: nextID(r.m.ID), endpoint: ep.Address, attempt: ep.Attempt}
	hctx, cancel := context.WithDeadline(std, until)
	defer cancel()
	if s.conn, err = r.o.Dial(hctx, ep.Address, r.files); err != nil {
		switch {
		case std.Err() != nil:
			return s, unloading, nil
		case errors.Is(err, context.DeadlineExceeded) || remote.StatusOf(err).Code == codes.Unavailable:
			return s, unanswered, err
		}
		// Each other end of the dial is a text of the kernel side: a refused form or
		// file, a missing pin with the reason revoked, or an identity of row 4 of ADR-061
		// decision 52, whose text is the whole reason.
		said := err.Error()
		if e, ok := errors.AsType[*remote.Error](err); ok {
			said = e.Message
			if e.Reason != "" {
				said += " (" + e.Reason + ")"
			}
		}
		return s, refused, r.fail("dial", s, err, said)
	}
	if err := s.conn.Handshake(hctx, r.peer(s)); err != nil {
		switch {
		case std.Err() != nil:
			return s, unloading, nil
		case fails(err):
			return s, refused, r.fail("handshake", s, err, r.said(s, err))
		}
		return s, unanswered, err
	}
	actx, cancel := context.WithDeadline(std, by)
	defer cancel()
	s.since = time.Now()
	err = s.conn.Activate(actx, s.id.String(), config)
	switch {
	case err == nil:
		r.handover(s)
		return s, activated, nil
	case std.Err() != nil:
		return s, unloading, nil
	case errors.Is(err, kernelside.ErrLost):
		return s, unanswered, err
	case fails(err):
		return s, refused, r.fail("activate", s, err, r.said(s, err))
	case errors.Is(err, context.DeadlineExceeded):
		return s, refused, r.fail("activate", s, err, "the instance of "+r.m.ID+" sent no Activated by the bound of its activation")
	}
	// An Activated with an error fails the proxy, which says its code alone; the kernel
	// side reads UNKNOWN and INTERNAL as a text (decision 9).
	code := "Unknown or Internal"
	if e, ok := errors.AsType[*remote.Error](err); ok {
		code = e.Code.String()
	}
	return s, refused, r.fail("activate", s, err, "the Activated of "+r.m.ID+" carried an error of the code "+code)
}

// peer is the Peer of the handshake of s: the id and the version of the kept manifest,
// and the check of the id and the verdict from the handshake entry of the gate (answer
// G2-Q6).
func (r *row) peer(s *session) kernelside.Peer {
	return kernelside.Peer{Activation: s.id, Plugin: r.m.ID, Version: r.m.Version, Release: r.o.Release, Log: r.log, ValidID: r.gate.ValidID,
		Verdict: func(_ context.Context, id kernelside.Identity) error {
			err := r.gate.Verdict(id.Kernel, id.Plugin, id.Digest, id.Definitions)
			if err != nil {
				text := err.Error()
				s.denied.Store(&text)
			}
			return err
		},
		Register:   func(_ context.Context, reg *remotev0.Register) error { return r.register(s, reg) },
		Unregister: func(_ context.Context, effect uint64) error { return r.unregister(s, effect) },
		Callback: func(_ context.Context, cb *remotev0.Callback) ([]byte, error) {
			if err := r.gate.Callback(cb.Definition); err != nil {
				return nil, gateStatus(err)
			}
			return nil, unknown("no value that the proxy injects has a wire form of a callback of " + cb.Definition)
		},
	}
}

// gateStatus is the refusal of a denial of the gate's handshake entry, gate-check-9 where
// it names check 9 and gate-check-3 otherwise (ADR-041 decisions 9 and 13).
func gateStatus(err error) error {
	reason := remote.ReasonGateCheck3
	if g, ok := errors.AsType[interface {
		error
		GateCheck() int
	}](err); ok && g.GateCheck() == 9 {
		reason = remote.ReasonGateCheck9
	}
	return remote.Status{Code: codes.FailedPrecondition, Reason: reason, Message: err.Error()}.Err()
}

func unknown(msg string) error {
	return remote.Status{Code: codes.Unimplemented, Reason: remote.ReasonUnknown, Message: msg}.Err()
}

// register judges a Register of s on the gate and registers a contribution with the
// dispatcher of its served version through the table of the adapters, as a child fiber of
// the proxy, unless an earlier activation holds an entry of its definition and name,
// which the activation of s takes over (ADR-041 decisions 9 and 18).
func (r *row) register(s *session, reg *remotev0.Register) error {
	l := reg.GetListener()
	if err := r.gate.Register(reg.Definition, l.GetHook(), l.GetStage()); err != nil {
		return gateStatus(err)
	}
	if l != nil {
		return unknown("no value that the proxy injects has a wire form of the listen method of " + l.Hook)
	}
	i := slices.IndexFunc(r.o.Adapters, func(a Adapter) bool { return a.Definition == reg.Definition })
	if i < 0 {
		return unknown("the proxy holds no kernel half of " + reg.Definition)
	}
	name, key := reg.GetContribution().GetName(), reg.Definition+" "+reg.GetContribution().GetName()
	r.mu.Lock()
	e := r.entries[key]
	taken := e != nil && e.epoch != s.id.Epoch
	if taken {
		e.conn, e.effect, e.epoch = s.conn, reg.EffectId, s.id.Epoch
	}
	r.mu.Unlock()
	switch {
	case taken:
		return nil
	case e != nil:
		return fmt.Errorf("%s: this activation holds a registration of the name %q already", reg.Definition, name)
	}
	e = &entry{r: r, conn: s.conn, effect: reg.EffectId, epoch: s.id.Epoch}
	f, err := r.mount(r.o.Adapters[i], name, e, reg.EffectId)
	if err != nil {
		return err
	}
	r.mu.Lock()
	e.fiber, r.entries[key] = f, e
	r.mu.Unlock()
	return nil
}

// mount registers e under name, with the effect id of its Register, as a child fiber,
// and waits for it, within half of
// Timings.Pong, since the reader of the session waits (kernelside.Peer).
func (r *row) mount(a Adapter, name string, e *entry, effect uint64) (f *kernel.Fiber, err error) {
	defer func() {
		if recover() != nil { // a mount on an activation that has ended
			f, err = nil, kernel.ErrInactiveEffect
		}
	}()
	f = r.c.Plugin(kernel.Plugin{ID: r.m.ID + " " + a.Definition + " " + strconv.Quote(name), Inject: []kernel.Dep{kernel.NeedKey(a.Key)},
		Apply: func(c *kernel.Context, _ any) error { return a.Register(c, name, e, effect) }}, nil)
	ctx, cancel := context.WithTimeout(r.c.Std(), r.t.Pong/2)
	defer cancel()
	err = f.Await(ctx)
	if st, serr := f.State(ctx); err == nil && (serr != nil || st != kernel.Active) {
		err = fmt.Errorf("the registration of %q is %s: %w", name, st, errors.Join(serr, context.DeadlineExceeded))
	}
	if err != nil {
		f.Dispose(context.Background())
		return nil, err
	}
	return f, nil
}

// unregister unwinds the entry of the effect of s.
func (r *row) unregister(s *session, effect uint64) error {
	r.mu.Lock()
	var f *kernel.Fiber
	for k, e := range r.entries {
		if e.conn == s.conn && e.effect == effect {
			f = e.fiber
			delete(r.entries, k)
		}
	}
	r.mu.Unlock()
	if f != nil {
		ctx, cancel := context.WithTimeout(r.c.Std(), r.t.Pong/2)
		defer cancel()
		f.Dispose(ctx)
		f.Await(ctx)
	}
	return nil
}

// handover makes s the current session and unwinds each entry that its activation did not
// register again by Activated (ADR-041 decision 18).
func (r *row) handover(s *session) {
	r.mu.Lock()
	var stale []*kernel.Fiber
	for k, e := range r.entries {
		if e.epoch != s.id.Epoch {
			stale = append(stale, e.fiber)
			delete(r.entries, k)
		}
	}
	r.cur = s
	r.mu.Unlock()
	for _, f := range stale {
		f.Dispose(context.Background())
	}
}

// Invoke is the call path of the kernel half of an entry: the session and the effect that
// hold it now, UNAVAILABLE at once while no session does (ADR-041 decision 18), and a call
// that the proxy cancels at its unload (decision 17).
func (e *entry) Invoke(ctx context.Context, _ uint64, method string, in, out any) error {
	r := e.r
	ctx, cancel := context.WithCancel(ctx)
	r.mu.Lock()
	conn, effect, n := e.conn, e.effect, r.call
	r.calls[n], r.call = cancel, r.call+1
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.calls, n)
		r.mu.Unlock()
		cancel()
	}()
	return conn.Invoke(ctx, effect, method, in, out)
}

func (r *row) cancelCalls() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, cancel := range r.calls {
		cancel()
	}
}

// run is the tracked work of an ACTIVE proxy: it forwards each committed config whole as
// UpdateConfig, and dials again after a lost session (ADR-041 decisions 16, 18 and 59).
func (r *row) run(std context.Context) error {
	for {
		r.mu.Lock()
		s := r.cur
		r.mu.Unlock()
		select {
		case <-std.Done():
			r.cancelCalls()
			return nil
		case <-r.cfg.Changed():
			if config, err := json.Marshal(r.cfg.Tree()); err == nil {
				s.conn.UpdateConfig(std, config) // an error or no answer ends the session as lost
			}
			continue
		case <-s.conn.Done():
		}
		why := s.conn.Err()
		if fails(why) {
			return r.fail("session", s, why, r.said(s, why))
		}
		if err := r.lost(s, why); err != nil {
			return err
		}
		if err := r.reconnect(std); err != nil {
			return err
		}
		if std.Err() != nil {
			return nil
		}
	}
}

// lost counts the loss of s: a held session sets the wait before a dial back to zero, and
// the eighth loss within LossWindow of sessions that were not held fails the proxy as
// flapping (ADR-041 decision 18).
func (r *row) lost(s *session, why error) error {
	now := time.Now()
	if now.Sub(s.since) >= r.t.Held {
		r.wait = 0
	} else {
		r.losses = append(slices.DeleteFunc(r.losses, func(t time.Time) bool { return now.Sub(t) >= r.t.LossWindow }), now)
		if len(r.losses) >= r.t.Losses {
			return r.fail("session", s, why, fmt.Sprintf("the instance of %s lost %d sessions within %v, none of them held: flapping", r.m.ID, len(r.losses), r.t.LossWindow))
		}
	}
	r.log.Warn("the session with a remote instance was lost: its calls fail at once with UNAVAILABLE behind the dispatcher's breaker while the proxy dials again within the reconnect budget",
		"endpoint", s.endpoint, "budget", r.t.Budget, "error", strconv.Quote(why.Error()))
	return nil
}

// reconnect dials again until an activation is ACTIVE, or the budget is exhausted, and
// then reports the instance and waits for the kernel to unload the proxy (ADR-041
// decision 18). A lookup that answers ErrNotReady counts as a dial that got no answer,
// and no report names it (answer G2-Q1).
func (r *row) reconnect(std context.Context) error {
	end := time.Now().Add(r.t.Budget)
	var last *session
	for time.Now().Before(end) {
		if !sleep(std, min(jitter(r.wait, r.t.Jitter), time.Until(end))) {
			return nil
		}
		r.wait = min(max(2*r.wait, r.t.FirstWait), r.t.LastWait)
		s, out, err := r.attempt(std, end, end)
		switch out {
		case activated, unloading:
			return nil
		case refused:
			return err
		case unanswered:
			last = s
		case notReady:
			last = nil
		}
	}
	r.report(std, last, "reconnect")
	return nil
}

// report reports the instance that last got no answer to sidecars, with its attempt value,
// and logs the reason of row 3 of ADR-061 decision 52, naming the step of the handshake;
// with none, the lookup found no line and nothing is reported. It then waits for the
// kernel to end the activation, as the check of sidecars refuses the proxy (ADR-041
// decision 18; answers G2-Q1 and G2-QE).
func (r *row) report(std context.Context, last *session, step string) {
	if last != nil {
		r.side.Report(r.m.ID, last.attempt)
		r.log.Warn("the handshake with a remote instance got no answer: reported to sidecars, the row waits for the next offer of its endpoint",
			"step", step, "endpoint", last.endpoint, "attempt", last.attempt,
			"reason", fmt.Sprintf("the instance of %s did not answer: run \"aiopsctl plugin start %s\"", r.m.ID, r.m.ID))
	} else {
		r.log.Info("the endpoint of a remote instance is not ready: the proxy made no dial, and the row waits for sidecars", "step", step)
	}
	<-std.Done()
}

// dispose is the disposer of the proxy: it cancels the calls in flight and ends the
// session with Deactivate, bounded by the smaller of Timings.Deactivate and half the
// dispose deadline (ADR-041 decision 17).
func (r *row) dispose(ctx context.Context) error {
	r.cancelCalls()
	r.mu.Lock()
	s := r.cur
	r.mu.Unlock()
	if s == nil {
		return nil
	}
	select {
	case <-s.conn.Done():
		return nil
	default:
		return s.conn.Deactivate(ctx)
	}
}

// fails says whether err, the end of a handshake or of a session, fails the proxy at once:
// a refusal that names a reason of the closed list, a bound or a broken rule among them,
// or a panic of a hook of the proxy, as kernelside reads it (ADR-041 decision 18).
func fails(err error) bool {
	e, ok := errors.AsType[*remote.Error](err)
	return ok && (e.Code == codes.Internal || slices.Contains([]string{remote.ReasonInactiveEffect, remote.ReasonInactive, remote.ReasonGateCheck9,
		remote.ReasonGateCheck3, remote.ReasonBound, remote.ReasonUnknown, remote.ReasonProtocol, remote.ReasonRevoked}, e.Reason))
}

// said is the reason of a refusal that ended a handshake or a session of s, err, in words
// of the proxy: the denial of the gate, the lists of majors, the reason of the closed list
// and the code, and of a text that the peer sent nothing (ADR-061 decisions 52 and 61).
func (r *row) said(s *session, err error) string {
	e, _ := errors.AsType[*remote.Error](err)
	switch {
	case e.Reason == "":
		return fmt.Sprintf("a hook of the proxy of %s panicked, and its session ended with %s", r.m.ID, e.Code)
	case e.Reason == remote.ReasonGateCheck3 && s.denied.Load() != nil:
		return *s.denied.Load()
	case e.Reason == remote.ReasonGateCheck3 && regexp.MustCompile(`^no common major: the kernel speaks \[[0-9 ]*\], the plugin \[[0-9 ]*\]$`).MatchString(e.Message):
		return "gate check 3: " + e.Message // the text of the kernel side, which holds numbers alone
	}
	f, ok := map[string]string{
		remote.ReasonGateCheck3: "the handshake of %s was denied with gate check 3",
		remote.ReasonGateCheck9: "the handshake of %s was denied with gate check 9",
		remote.ReasonBound:      "the instance of %s passed a bound of the remote protocol",
		remote.ReasonProtocol:   "the instance of %s broke a rule of the remote protocol",
		remote.ReasonRevoked:    "the pin of %s is absent, or is not the certificate that its session was opened with",
	}[e.Reason]
	if !ok {
		f = "the session of %s ended with " + e.Code.String()
	}
	return fmt.Sprintf(f+" (%s)", r.m.ID, e.Reason)
}

// failure is the error of a failed proxy: the reason of the row, and why, which the log
// holds.
type failure struct {
	said string
	why  error
}

func (f failure) Error() string { return f.said }
func (f failure) Unwrap() error { return f.why }

// fail logs the end of the proxy at step with the text of why quoted, and returns the
// failure whose text is said, which names the step of the handshake (answer G2-QE).
func (r *row) fail(step string, s *session, why error, said string) error {
	r.log.Error("the handshake or the session with a remote instance failed: the proxy fails", "step", step, "endpoint", s.endpoint,
		"reason", said, "error", strconv.Quote(why.Error()))
	return failure{said, why}
}

// sleep waits d, and says whether the activation is still live.
func sleep(std context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-std.Done():
		return false
	}
}

// jitter changes d by up to the part j of it at random (ADR-041 decision 18).
func jitter(d time.Duration, j float64) time.Duration {
	return d + time.Duration(float64(d)*j*(2*rand.Float64()-1))
}
