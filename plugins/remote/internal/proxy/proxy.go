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
//   - At load, all attempts share the deadline reckoned from the start of Apply.
//     The handshake takes at most four fifths of the time left, so the proxy can
//     report an instance that does not answer. On reconnect, Activate gets the
//     full load duration, cut short at the end of the budget (ADR-041 decision 16).
//   - Each accepted registration is a child fiber of the proxy, an effect of its fiber
//     that holds that one registration with the dispatcher, so that an Unregister, or an
//     entry that a new activation does not take over, unwinds it alone. A dispatcher
//     guards each activation that registers, so each registration has its own breaker.
//     The kernel lists no child in the ledger of its parent, so each registration is also
//     a scope of the proxy fiber, labelled as the registration's own effect is, whose
//     disposer disposes the child: the ledger of the proxy fiber holds the registration,
//     as the obligations half of a suite has it of the fiber of a contribution. A call of
//     a registration that is unwound answers kernel.ErrInactive.
//   - A callback, and a listener Register, that the gate admits are served through the
//     wire forms of answer G2-Q7 on the value of the key of the definition that it names,
//     which the caller of New passes as a Callback (answer G2-QA): the key whose name is
//     that of the definition, as the key probe is that of the definition probe. A listener
//     is a child fiber, as a registration is, that needs that key and declares the hook at
//     its stage. A definition with no Callback, a value with no wire form, and a method
//     that the value does not have are answered unknown. The value of a key that uses lists
//     as want is held by a When child while a provider is ACTIVE, and a callback of it is
//     answered inactive while none is, so the instance keeps its telemetry until then.
//   - Each callback runs under the handle of the tenant of the connection, default, which
//     the proxy mints once per activation of its own. No frame names a tenant (the addition
//     of 2026-12-23 under decision 35; ADR-064 decision 39). A call of the kernel for another
//     tenant does not reach the instance, whatever the profile says of its tenants: a gate then
//     denies, and a registry gets the error (ADR-066, the review of 2026-12-24).
//   - What an instance sends of metrics, spans and log lines is read in telemetry.go, within
//     the bounds of the row.
//   - The generation of Activate is a label for logs, and the proxy hears no generation
//     of the composition: it writes the activation id there.
package proxy

import (
	"bytes"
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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/kernelside"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// Adapter is one entry of the table of the generated adapters (answer G2-Q14): the
// definition, as Register names it, the key of its registry, Register, which registers
// the kernel half of the adapter, made on call and effect and on the spec of the Register,
// under name with the registry that c injects, and Label, the label of the effect of that registration.
type Adapter struct {
	Definition string
	Key        kernel.AnyKey
	Register   func(c *kernel.Context, name string, spec []byte, call remote.Invoker, effect uint64) error
	Label      func(name string) string
}

// Callback is a definition marked callback that the values of the proxy may serve
// (answers G2-QA and G2-Q7): its name, as a Callback and a listener Register name it
// before the @; the Need and the Want of its key, which a uses entry takes; the hooks
// marked remote that it owns, one HookUse per stage; Listens, what a listener on one of them
// needs, such as the scrub of what crosses, which a row that lists the hook waits for; and Of,
// which reads the value of the key on the context of a fiber that needs it. A form that a class does not have is the zero
// Dep, which no uses entry takes: metrics and tracer are never a Need, and a key that is
// provider-bound never a Want. A definition of which only the hooks cross has neither, and so has
// credentials, whose key no manifest takes. Of is nil for metrics and tracer, which the proxy answers
// itself within the bounds of the row.
type Callback struct {
	Definition string
	Need, Want kernel.Dep
	Hooks      []kernel.HookUse
	Listens    kernel.Dep
	Of         func(c *kernel.Context) any
}

// injects is d where it names a key.
func injects(all ...kernel.Dep) (out []kernel.Dep) {
	for _, d := range all {
		if d.Key() != nil && !slices.ContainsFunc(out, func(o kernel.Dep) bool { return o.Key() == d.Key() }) {
			out = append(out, d)
		}
	}
	return out
}

// Options is what the caller of New passes besides the manifest: the dial of the seam,
// which takes the endpoint that sidecars gave and the files under the home (answers
// G2-Q4 and G2-QC), the construction data of the kernel side (ADR-041 decision 16), the
// limits of the process for a remote plugin, whose Load is the kernel's load deadline, the
// table of the adapters, the callbacks that the values may serve and the release that
// Hello.diagnostics carries.
type Options struct {
	Dial      func(ctx context.Context, endpoint string, files kernelside.Files) (*kernelside.Conn, error)
	Timings   kernelside.Timings
	Limits    launch.RemoteLimits // each positive; zero only for a value never mounted
	Report    func(string)        // optional, one mount's first-party reason; empty clears it
	Adapters  []Adapter
	Callbacks []Callback
	Release   string
	// AnyTenant hands the instance the calls for every tenant, as the suites of the definitions
	// ask one instance for several. Over alone sets it, which the check runner alone calls.
	AnyTenant bool

	reconnectEnd func(time.Time) // a hook of the tests, called with the end of each reconnect budget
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
	for _, k := range o.Callbacks {
		if slices.ContainsFunc(k.Hooks, func(u kernel.HookUse) bool {
			return slices.Contains(m.Hooks, plugin.HookRef{Hook: u.Hook(), Stage: u.Stage()})
		}) {
			defined.Inject = injects(append(defined.Inject, k.Listens)...)
		}
	}
	t := o.Timings.Resolve()
	return plugin.FromManifest(defined, m, set, func(c *kernel.Context, m plugin.Manifest, cfg *plugin.ManifestConfig) error {
		r := &row{o: o, t: t, m: m, kept: kept, cfg: cfg, entries: map[string]*entry{}, unwound: map[string]*entry{}, calls: map[uint64]context.CancelFunc{}}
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

	tenant  tenants.Handle                        // of every callback
	bounds  metrics.Bounds                        // of what the instance sends as telemetry
	rate    bucket                                // of its exports, over every session
	reading sync.Mutex                            // held by the export of metrics or of tracer that is read
	dropped metrics.Instrument                    // what passed a bound, by its reason
	wants   map[string]*atomic.Pointer[boundView] // by definition, of the keys that uses lists as want

	mu      sync.Mutex
	cur     *session                      // the session of the last activation
	entries map[string]*entry             // the registrations, by definition and name
	unwound map[string]*entry             // those that a handover unwinds, until a Register of theirs or the end of the row
	calls   map[uint64]context.CancelFunc // the calls in flight
	call    uint64

	// Apply, and after it the run of the tracked work alone, read and write these (ADR-041
	// decision 18).
	wait   time.Duration // the last wait before a dial
	losses []time.Time   // the sessions lost within LossWindow that were not held

	stepping atomic.Pointer[session] // the session of a step in flight, which the unload closes
}

// session is one connection and its activation.
type session struct {
	conn              *kernelside.Conn
	id                remote.ID
	endpoint, attempt string
	since             time.Time              // Activate was sent
	denied            atomic.Pointer[string] // the denial of the gate's verdict
	sent              *telemetry             // what its activation sent, from just before Activate
}

// entry is one registration with a dispatcher: a child fiber, the context that holds
// the registration in it and the scope that disposes it, and the session and the effect
// whose calls it carries, which a later activation takes over.
type entry struct {
	r      *row
	fiber  *kernel.Fiber
	held   atomic.Pointer[kernel.Context]
	scope  *kernel.EffectHandle
	conn   *kernelside.Conn
	effect uint64
	epoch  uint64
	spec   []byte // of the Register that made it
}

// unwind ends the registration of e, its scope and its child fiber, within ctx.
func (e *entry) unwind(ctx context.Context) {
	if e.scope != nil {
		e.scope.RequestWithdraw()
	}
	e.fiber.Dispose(ctx)
	e.fiber.Await(ctx)
}

func (r *row) apply(c *kernel.Context) error {
	start := time.Now()
	if r.o.Report != nil {
		r.o.Report("") // a retry reuses the value, not the last activation's reason
	}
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
	if r.bounds, err = r.boundsOf(c); err != nil {
		return err
	}
	if r.tenant, err = tenants.MintKey.Of(c).Mint("default"); err != nil {
		return fmt.Errorf("%s: the handle of the tenant of its callbacks: %w", r.m.ID, err)
	}
	r.dropped = metrics.For(c).Counter(droppedTotal, "What an instance of a remote plugin sent past a bound of telemetry, by the reason.", "reason")
	r.want()
	c.Defer("remote session", r.dispose)
	c.Go("remote unload", func(std context.Context) error {
		<-std.Done()
		if s := r.stepping.Load(); s != nil {
			s.conn.Close()
		}
		return nil
	})
	std := c.Std()
	end := start.Add(r.o.Limits.Load)
	until := r.handshakeBound(start, end)
	var last *session
	for {
		s, out, err := r.attempt(std, until, end)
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
		case lost:
			// A session lost before Activated was ACTIVE on the wire: it is a loss, and the
			// dial after it has a handshake wait of its own, under the same end of the load
			// (ADR-041 decisions 9, 16 and 18).
			if err := r.lost(s, err); err != nil {
				return err
			}
			last, until = nil, r.handshakeBound(time.Now(), end)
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

// handshakeBound limits one handshake wait, including its retries, to four
// fifths of the remaining load. Subtract a fifth to avoid multiplying a duration.
func (r *row) handshakeBound(start, end time.Time) time.Time {
	left := end.Sub(start)
	return start.Add(min(r.t.Handshake, left-left/5))
}

// dialContext carries the hard stop of the handshake in Context.Done.
// The kernel side takes four fifths of the advertised time left; give it
// back the quarter reserved for reporting, once, after setup. Even a late
// dial or a slow handshake cannot move the underlying timer.
type dialContext struct {
	context.Context
	deadline time.Time
}

func (c dialContext) Deadline() (time.Time, bool) { return c.deadline, true }

// outcome is the end of an attempt at an activation.
type outcome int

const (
	activated  outcome = iota // Activated came with no error: the activation is ACTIVE
	notReady                  // no dial: Endpoint answered ErrNotReady, its provider has gone, or its answer came after the wait
	unanswered                // the dial or the handshake got no answer
	lost                      // the session ended after Activate with no Activated: a loss
	refused                   // a refusal that fails the proxy (ADR-041 decision 18)
	unloading                 // the activation of the proxy ended
)

// attempt makes one activation: Endpoint, the dial and the handshake by until, the end of
// the handshake wait, and Activate by by (ADR-041 decisions 6 to 9, 16 and 28). An attempt
// that the unload ends closes the connection of its dial, which the dial may return after
// the activation has ended and which no step then uses (decision 17).
func (r *row) attempt(std context.Context, until, by time.Time) (s *session, out outcome, _ error) {
	defer func() {
		if out == unloading && s != nil && s.conn != nil {
			s.conn.Close()
		}
		if out != activated && s != nil {
			s.sent.end()
		}
	}()
	config, err := json.Marshal(r.cfg.Tree())
	if err != nil {
		return &session{}, refused, r.fail("activate", &session{}, err, "the config of "+r.m.ID+" is not JSON")
	}
	if said := r.oversize(config); said != "" {
		return &session{}, refused, r.fail("activate", &session{}, errors.New(said), said)
	}
	ep, err := r.side.Endpoint(r.m.ID)
	switch {
	case std.Err() != nil:
		return nil, unloading, nil
	case err != nil:
		return nil, notReady, err
	}
	// A lookup can take time, and no dial may start at or after the end of the handshake
	// wait or the reconnect budget. A lookup that ends there is treated as one that got no
	// answer: no session is made and no attempt that was never dialled is reported, while
	// the report after the wait or budget looks the endpoint up again and reports a line
	// that comes back (ADR-041 decision 18 and its note of 2026-12-06; ADR-061 decision 61,
	// note of 2026-12-14).
	if !time.Now().Before(until) {
		return nil, notReady, nil
	}
	s = &session{id: nextID(r.m.ID), endpoint: ep.Address, attempt: ep.Attempt}
	stop, cancel := context.WithDeadline(std, until)
	defer cancel()
	// Session and context setup can consume the rest of the wait.
	if std.Err() != nil {
		return nil, unloading, nil
	}
	left := time.Until(until)
	if left <= 0 {
		return nil, notReady, nil
	}
	hctx := dialContext{Context: stop, deadline: until.Add(left / 4)}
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
		// The diagnostic may name a local file or an invalid endpoint.
		// Only the proxy's own words belong in the verdict.
		reason := "the dial of " + r.m.ID + " was refused before the handshake"
		if e, ok := errors.AsType[*remote.Error](err); ok {
			said = e.Message
			if e.Reason != "" {
				said += " (" + e.Reason + ")"
				if e.Reason == remote.ReasonRevoked {
					reason = "the pin of " + r.m.ID + " is absent (revoked)"
				}
			} else if e.Code == codes.Unauthenticated && identityReason(r.m.ID, said) {
				reason = said
			}
		}
		r.tell(reason)
		return s, refused, r.fail("dial", s, err, said)
	}
	if !time.Now().Before(until) {
		s.conn.Close()
		return s, unanswered, context.DeadlineExceeded
	}
	if err := r.step(std, s, func() error { return s.conn.Handshake(hctx, r.peer(s)) }); err != nil {
		switch {
		case std.Err() != nil:
			return s, unloading, nil
		case fails(err):
			return s, refused, r.fail("handshake", s, err, r.said(s, err))
		}
		if code, ok := declined(err); ok {
			return s, refused, r.fail("handshake", s, err, r.codeReason("handshake", code))
		}
		return s, unanswered, err
	}
	// A successful return can race the deadline. Never start an activation
	// for a handshake which did not finish within the wait.
	if !time.Now().Before(until) {
		s.conn.Close()
		return s, unanswered, context.DeadlineExceeded
	}
	// At load, by already bounds the whole Apply. On reconnect it is the
	// budget end, so cap Activate itself at one load duration (decision 16).
	if limit := time.Now().Add(r.o.Limits.Load); limit.Before(by) {
		by = limit
	}
	actx, cancel := context.WithDeadline(std, by)
	defer cancel()
	s.sent = r.collect(actx)
	s.since = time.Now()
	err = r.step(std, s, func() error { return s.conn.Activate(actx, s.id.String(), config) })
	switch {
	case err == nil:
		r.handover(s)
		return s, activated, nil
	case std.Err() != nil:
		return s, unloading, nil
	case errors.Is(err, kernelside.ErrLost):
		if code, ok := declined(err); ok {
			return s, refused, r.fail("activate", s, err, r.codeReason("session", code))
		}
		return s, lost, err
	case fails(err):
		return s, refused, r.fail("activate", s, err, r.said(s, err))
	case errors.Is(err, context.DeadlineExceeded) && !time.Now().Before(by):
		return s, refused, r.fail("activate", s, err, "the instance of "+r.m.ID+" sent no Activated by the bound of its activation")
	}
	// An Activated with an error fails the proxy, which says its code alone, DEADLINE_EXCEEDED
	// of the plugin's own before the bound among them; the kernel side reads UNKNOWN and
	// INTERNAL as a text (decision 9).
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
		Logs:       r.logs,
		Callback: func(ctx context.Context, cb *remotev0.Callback) ([]byte, error) {
			if err := r.gate.Callback(cb.Definition); err != nil {
				return nil, gateStatus(err)
			}
			srv, err := r.server(s, cb.Definition)
			if err != nil {
				return nil, err
			}
			out, err := srv.ServeCallback(tenants.With(ctx, r.tenant), cb.Method, cb.Payload, cb.Handle)
			if errors.Is(err, errors.ErrUnsupported) {
				return nil, unknown(cb.Definition + " has no callback " + strconv.Quote(cb.Method))
			}
			if held, ok := errors.AsType[*remote.Withheld](err); ok {
				r.log.Warn("a callback failed, and the instance is not told why", "definition", held.Definition, "method", cb.Method, "error", held.Err)
			}
			return out, err
		},
	}
}

// boundView is the value of a key that uses lists as want, on a When child of the proxy.
type boundView struct{ v any }

// want holds the value of each key that uses lists as want while a provider is ACTIVE.
// It waits for those that are ACTIVE now, so that the first callback finds them.
func (r *row) want() {
	r.wants = map[string]*atomic.Pointer[boundView]{}
	for _, u := range r.m.Uses {
		k, ok := r.callback(u.Key)
		if !ok || u.As != "want" || k.Of == nil {
			continue
		}
		at := new(atomic.Pointer[boundView])
		r.wants[k.Definition] = at
		r.when(r.c.Std(), k.Want.Key(), func(w *kernel.Context) error {
			w.Defer("callbacks of "+k.Definition, func(context.Context) error { at.Store(nil); return nil })
			at.Store(&boundView{of(w, k)})
			return nil
		})
	}
}

// when mounts a child of the proxy that runs body while key has an ACTIVE provider, waits
// within ctx while body runs the first time, and returns the child, or nil where the
// activation of the proxy has ended.
func (r *row) when(ctx context.Context, key kernel.AnyKey, body func(*kernel.Context) error) (f *kernel.Fiber) {
	defer func() {
		if recover() != nil {
			f = nil
		}
	}()
	f = r.c.When([]kernel.Dep{kernel.NeedKey(key)}, body)
	f.Await(ctx)
	return f
}

// server is the wire form of the callbacks of definition for the activation of s: of
// metrics and tracer the one of the proxy, and of another the value of its key.
func (r *row) server(s *session, definition string) (remote.CallbackServer, error) {
	k, ok := r.callback(definition)
	none := fmt.Errorf("no provider of %s is ACTIVE: %w", k.Definition, kernel.ErrInactive)
	var srv remote.CallbackServer
	switch at := r.wants[k.Definition]; {
	case !ok:
	case k.Of == nil:
		if srv = s.sent.server(k.Definition); srv == nil {
			return nil, none
		}
	case at == nil:
		srv, _ = of(r.c, k).(remote.CallbackServer)
	default:
		view := at.Load()
		if view == nil {
			return nil, none
		}
		srv, _ = view.v.(remote.CallbackServer)
	}
	if srv == nil {
		return nil, unknown("no value that the proxy injects has a wire form of a callback of " + definition)
	}
	return srv, nil
}

// callback is the Callback of the definition that a frame names as name@major.minor.
func (r *row) callback(definition string) (Callback, bool) {
	name, _, _ := strings.Cut(definition, "@")
	i := slices.IndexFunc(r.o.Callbacks, func(k Callback) bool { return k.Definition == name })
	if i < 0 {
		return Callback{}, false
	}
	return r.o.Callbacks[i], true
}

// of is the value of the key of k on c, or nil where c does not read it.
func of(c *kernel.Context, k Callback) (v any) {
	defer func() {
		if recover() != nil {
			v = nil
		}
	}()
	if k.Of == nil {
		return nil
	}
	return k.Of(c)
}

// gateStatus is the refusal of a denial of the gate's handshake entry: PERMISSION_DENIED
// with gate-check-9 where it names check 9, and FAILED_PRECONDITION with gate-check-3
// otherwise (ADR-041 decisions 9, 10 and 13).
func gateStatus(err error) error {
	code, reason := codes.FailedPrecondition, remote.ReasonGateCheck3
	if g, ok := errors.AsType[interface {
		error
		GateCheck() int
	}](err); ok && g.GateCheck() == 9 {
		code, reason = codes.PermissionDenied, remote.ReasonGateCheck9
	}
	return remote.Status{Code: code, Reason: reason, Message: err.Error()}.Err()
}

func unknown(msg string) error {
	return remote.Status{Code: codes.Unimplemented, Reason: remote.ReasonUnknown, Message: msg}.Err()
}

// register judges a Register of s on the gate and registers a contribution with the
// dispatcher of its served version through the table of the adapters, as a child fiber of
// the proxy, unless an earlier activation holds an entry of its definition and name,
// which the activation of s takes over where the spec is the same (ADR-041 decisions 9 and
// 18): one with another spec leaves the dispatcher as below. An entry of that
// definition and name that the activation of s did not take over by Activated leaves the
// dispatcher first, so that its name, which it holds until its child fiber is disposed,
// does not refuse the new one.
func (r *row) register(s *session, reg *remotev0.Register) error {
	l := reg.GetListener()
	if err := r.gate.Register(reg.Definition, l.GetHook(), l.GetStage()); err != nil {
		return gateStatus(err)
	}
	e := &entry{r: r, conn: s.conn, effect: reg.EffectId, epoch: s.id.Epoch, spec: reg.GetContribution().GetSpec()}
	name, label, p, err := r.holder(reg, e)
	if err != nil {
		return err
	}
	apply := p.Apply
	p.Apply = func(c *kernel.Context, cfg any) error { e.held.Store(c); return apply(c, cfg) }
	key := reg.Definition + " " + name
	r.mu.Lock()
	held, old := r.entries[key], r.unwound[key]
	delete(r.unwound, key)
	taken := held != nil && held.epoch != s.id.Epoch
	switch {
	case taken && !bytes.Equal(held.spec, e.spec): // the dispatcher read the spec before, and no longer holds what this one says
		held, old, taken = nil, held, false
		delete(r.entries, key)
	case taken:
		held.conn, held.effect, held.epoch = s.conn, reg.EffectId, s.id.Epoch
	}
	r.mu.Unlock()
	switch {
	case taken:
		return nil
	case held != nil:
		return fmt.Errorf("%s: this activation holds a registration of the name %q already", reg.Definition, name)
	}
	// The reader of the session waits, so the unwind and the mount end within half of
	// Timings.Pong together (kernelside.Peer).
	ctx, cancel := context.WithTimeout(r.c.Std(), r.t.Pong/2)
	defer cancel()
	if old != nil {
		old.unwind(ctx)
	}
	if e.fiber, err = r.mount(ctx, p, reg.Definition, name); err != nil {
		return err
	}
	// The setup of the scope runs on the transition lane of the proxy fiber, after its
	// Apply when the Register comes during Activate, so it is not awaited here.
	f := e.fiber
	if e.scope, err = r.c.RequestEffectScope(label, func(sc *kernel.EffectScope) error {
		return sc.Defer(label, func(ctx context.Context) error { f.Dispose(ctx); return f.Await(ctx) })
	}); err != nil {
		f.Dispose(context.Background())
		return err
	}
	r.mu.Lock()
	r.entries[key] = e
	r.mu.Unlock()
	return nil
}

// holder returns the name of what reg registers, a contribution's name or a listener's
// hook@stage, the label of its effect, and the plugin of the child fiber that holds it for
// e: the kernel half of the adapter of its definition, registered with the dispatcher, or
// a listener through the wire form of the listen method of the key that owns the hook
// (answers G2-Q14 and G2-Q7).
func (r *row) holder(reg *remotev0.Register, e *entry) (string, string, kernel.Plugin, error) {
	if l := reg.GetListener(); l != nil {
		k, ok := r.callback(reg.Definition)
		i := slices.IndexFunc(k.Hooks, func(u kernel.HookUse) bool { return u.Hook() == l.Hook && u.Stage() == l.Stage })
		if !ok || i < 0 {
			return "", "", kernel.Plugin{}, unknown("the proxy holds no hook " + l.Hook + " at the stage " + l.Stage + " of " + reg.Definition)
		}
		return l.Hook + "@" + l.Stage, k.Definition + ":" + l.Hook + "/" + l.Stage, kernel.Plugin{Inject: injects(k.Need, k.Listens), Hooks: k.Hooks[i : i+1], Apply: func(c *kernel.Context, _ any) error {
			srv, _ := of(c, k).(remote.ListenServer)
			if srv == nil {
				return unknown("no value that the proxy injects has a wire form of the listen method of " + l.Hook)
			}
			return srv.ServeListen(c, l.Hook, l.Stage, func(ctx context.Context, method string, in, out any) error { return e.Invoke(ctx, 0, method, in, out) })
		}}, nil
	}
	// The table holds one adapter per major, and the gate has judged the minor (check 3).
	i := slices.IndexFunc(r.o.Adapters, func(a Adapter) bool { return majorOf(a.Definition) == majorOf(reg.Definition) })
	if i < 0 {
		return "", "", kernel.Plugin{}, unknown("the proxy holds no kernel half of " + reg.Definition)
	}
	a, name := r.o.Adapters[i], reg.GetContribution().GetName()
	return name, a.Label(name), kernel.Plugin{Inject: []kernel.Dep{kernel.NeedKey(a.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			return a.Register(c, name, reg.GetContribution().GetSpec(), e, reg.EffectId)
		}}, nil
}

// majorOf is the name and the major of a definition version name@major.minor.
func majorOf(definition string) string {
	name, version, _ := strings.Cut(definition, "@")
	major, _, _ := strings.Cut(version, ".")
	return name + "@" + major
}

// mount mounts p, which holds the registration name of definition, as a child fiber, and
// waits for it within ctx.
func (r *row) mount(ctx context.Context, p kernel.Plugin, definition, name string) (f *kernel.Fiber, err error) {
	defer func() {
		if recover() != nil { // a mount on an activation that has ended
			f, err = nil, kernel.ErrInactiveEffect
		}
	}()
	p.ID = r.m.ID + " " + definition + " " + strconv.Quote(name)
	f = r.c.Plugin(p, nil)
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
	var gone *entry
	for k, e := range r.entries {
		if e.conn == s.conn && e.effect == effect {
			gone = e
			delete(r.entries, k)
		}
	}
	r.mu.Unlock()
	if gone != nil {
		ctx, cancel := context.WithTimeout(r.c.Std(), r.t.Pong/2)
		defer cancel()
		gone.unwind(ctx)
	}
	return nil
}

// handover makes s the current session and unwinds each entry that its activation did not
// register again by Activated (ADR-041 decision 18), which a Register of its definition
// and name in that activation, or in a later one, waits for (register): the entries that
// an earlier handover still unwinds are kept. An entry stays until a Register of its key
// takes it, at most one for each name that the instance registered, and goes with the row.
func (r *row) handover(s *session) {
	r.tell("")
	r.mu.Lock()
	var stale []*entry
	for k, e := range r.entries {
		if e.epoch != s.id.Epoch {
			stale = append(stale, e)
			r.unwound[k] = e
			delete(r.entries, k)
		}
	}
	r.cur = s
	r.mu.Unlock()
	ended, cancel := context.WithCancel(context.Background())
	cancel() // the unwind is requested and not awaited
	for _, e := range stale {
		e.unwind(ended)
	}
}

// Invoke is the call path of the kernel half of an entry: the session and the effect that
// hold it now, UNAVAILABLE at once while no session does (ADR-041 decision 18), and a call
// that the proxy cancels at its unload (decision 17).
func (e *entry) Invoke(ctx context.Context, _ uint64, method string, in, out any) error {
	return e.call(ctx, func(ctx context.Context, conn *kernelside.Conn, effect uint64) error {
		return conn.Invoke(ctx, effect, method, in, out)
	})
}

// Stream is Invoke for a call that is a stream (kernelside.Conn.Stream).
func (e *entry) Stream(ctx context.Context, _ uint64, method string, do func(send, recv func(any) error) error) error {
	return e.call(ctx, func(ctx context.Context, conn *kernelside.Conn, effect uint64) error {
		return conn.Stream(ctx, effect, method, do)
	})
}

func (e *entry) call(ctx context.Context, do func(context.Context, *kernelside.Conn, uint64) error) error {
	r := e.r
	if c := e.held.Load(); c == nil || !live(c) {
		return kernel.ErrInactive
	}
	if h, _ := tenants.FromContext(ctx); h.Tenant() != "" && h.Tenant() != r.tenant.Tenant() && !r.o.AnyTenant {
		return fmt.Errorf("%s: the instance serves the tenant %s alone, and the call is for %s: one instance for each tenant is not there yet (ADR-065 decision 5)", r.m.ID, r.tenant.Tenant(), h.Tenant())
	}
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
	return do(ctx, conn, effect)
}

// live says whether the activation of c has not ended.
func live(c *kernel.Context) bool {
	leave, ok := c.Enter()
	if ok {
		leave()
	}
	return ok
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
		case <-r.cfg.Changed():
			if config, err := json.Marshal(r.cfg.Tree()); err == nil {
				if said := r.oversize(config); said != "" {
					return r.fail("update config", s, errors.New(said), said)
				}
				// An error or no answer ends the session as lost.
				r.step(std, s, func() error { return s.conn.UpdateConfig(std, config) })
			}
			continue
		case <-s.conn.Done():
			s.sent.end()
		}
		// The unload closes the session of a step in flight, so a session that ends once the
		// activation has ended is no loss (decision 17).
		if std.Err() != nil {
			r.cancelCalls()
			return nil
		}
		why := s.conn.Err()
		if fails(why) {
			return r.fail("session", s, why, r.said(s, why))
		}
		if code, ok := declined(why); ok {
			return r.fail("session", s, why, r.codeReason("session", code))
		}
		if err := r.lost(s, why); err != nil {
			return err
		}
		if err := r.reconnect(std); err != nil {
			return err
		}
	}
}

// step runs do, a step of the session of s, unless the activation of the proxy has ended,
// with s marked as the session of a step in flight, which the tracked work "remote unload"
// closes at the unload. The kernel side cuts the send of a frame at the deadline of its
// step or at Timings.Pong alone, so a frame that an instance that does not read holds
// unsent would otherwise hold the drain of the proxy fiber past its deadline (ADR-041
// decision 17; ADR-034, the S2b part, case 7); the disposer then finds the session ended
// and sends no Deactivate. The mark is set before the check of std, and the unload reads
// it after std ends, so a step that starts as the unload begins is closed or not run; an
// attempt that a step not run ends closes its connection itself.
func (r *row) step(std context.Context, s *session, do func() error) error {
	r.stepping.Store(s)
	defer r.stepping.Store(nil)
	if err := std.Err(); err != nil {
		return err
	}
	return do()
}

// lost counts the loss of s, a session that ended with no Deactivate after its Activate,
// with or without its Activated: a held session sets the wait before a dial back to zero,
// and the eighth loss within LossWindow of sessions that were not held fails the proxy as
// flapping (ADR-041 decisions 18 and 37).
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
// and no report names it (answer G2-Q1). A session lost before Activated is a loss, and
// the budget runs again from it, since it was ACTIVE on the wire.
func (r *row) reconnect(std context.Context) error {
	end := r.reconnectBudget()
	var last *session
	for time.Now().Before(end) {
		if !sleep(std, min(jitter(r.wait, r.t.Jitter), time.Until(end))) {
			return nil
		}
		if !time.Now().Before(end) {
			break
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
		case lost:
			if err := r.lost(s, err); err != nil {
				return err
			}
			last, end = nil, r.reconnectBudget()
		}
	}
	r.report(std, last, "reconnect")
	return nil
}

// reconnectBudget starts a reconnect budget and returns its end, passing it to the test
// hook of the options of r.
func (r *row) reconnectBudget() time.Time {
	end := time.Now().Add(r.t.Budget)
	if r.o.reconnectEnd != nil {
		r.o.reconnectEnd(end)
	}
	return end
}

// report reports the instance that last got no answer to sidecars, with its attempt value,
// and logs the reason of row 3 of ADR-061 decision 52, naming the step of the handshake.
// With none, the last lookup answered ErrNotReady: the check that it asked for refuses the
// proxy, or, where the line came back before that check, admits it. A report names the
// attempt that was dialled, and the provider holds nothing for an attempt that its line no
// longer has, as when plugin enable writes a new one between the last lookup and the
// report, so its check admits the proxy again. Either way the proxy looks the endpoint up
// again every Timings.FirstWait while its activation lives, and reports a line whose
// attempt it has not reported last, as it reports an instance that did not answer, since
// its wait or its budget has ended, and it tells the no-answer text before that report,
// since the report can end the activation. The check of sidecars then refuses the proxy,
// the kernel ends the activation, and the next offer loads it again (ADR-041 decision 18;
// answers G2-Q1 and G2-QE; decided under the owner's delegation of 2026-12-05).
func (r *row) report(std context.Context, last *session, step string) {
	var reported *string
	said := fmt.Sprintf("the instance of %s did not answer: run \"aiopsctl plugin start %s\"", r.m.ID, r.m.ID)
	if last == nil {
		r.log.Info("the endpoint of a remote instance is not ready: the proxy made no dial, and the row waits for sidecars", "step", step)
	} else {
		r.tell(said) // Report can end the activation before the log is written.
		r.side.Report(r.m.ID, last.attempt)
		reported = &last.attempt
		r.log.Warn("the handshake with a remote instance got no answer: reported to sidecars, the row waits for the next offer of its endpoint",
			"step", step, "endpoint", last.endpoint, "attempt", last.attempt,
			"reason", said)
	}
	for sleep(std, r.t.FirstWait) {
		ep, err := r.side.Endpoint(r.m.ID)
		if err != nil || reported != nil && ep.Attempt == *reported {
			continue
		}
		r.log.Info("the line of a remote instance came back, or took another attempt, after the last lookup: reported to sidecars, the row waits for its next offer",
			"step", step, "endpoint", ep.Address, "attempt", ep.Attempt, "reason", said)
		r.tell(said)
		r.side.Report(r.m.ID, ep.Attempt)
		reported = &ep.Attempt
	}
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
		err := s.conn.Deactivate(ctx)
		if errors.Is(err, context.DeadlineExceeded) {
			r.log.Warn("the remote session closed at the Deactivate deadline", "error", err)
		}
		return err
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

// codeReason is the reason of a refusal that names the code with which the instance
// refused step, handshake or session, and no reason that the kernel side knows (ADR-041
// decision 10, its note of 2026-12-07 under decision 35).
func (r *row) codeReason(step, code string) string {
	return "the instance of " + r.m.ID + " refused the " + step + " with the code " + code + " and no reason that the kernel knows"
}

// declined is the code of the status with which the instance refused the Hello or the
// session of a handshake with no reason that the kernel side knows, and says whether it is
// a refusal. Dial has authenticated the instance, so any code but those after which the
// proxy dials again, of an instance that does not answer or is busy, UNAVAILABLE,
// DEADLINE_EXCEEDED and RESOURCE_EXHAUSTED, or of a call that the proxy cancelled, is read
// on its code alone, as decision 10 has a receiver with no reason act, and fails the proxy
// with a reason of row 5 of ADR-061 decision 52, never the row 3 of an instance that did
// not answer (ADR-041 decisions 10 and 18; decided under the owner's delegation of
// 2026-12-05). The kernel side reads UNKNOWN and INTERNAL as a text, so neither is told
// from the other, and a session that the instance refuses as a lost session that holds
// the status of its stream.
func declined(err error) (string, bool) {
	code := codes.Unknown
	switch e, read := errors.AsType[*remote.Error](err); {
	case errors.Is(err, kernelside.ErrNoSession), errors.Is(err, kernelside.ErrClosed), errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return "", false
	case errors.Is(err, kernelside.ErrLost):
		st, ok := status.FromError(err)
		if !ok {
			return "", false
		}
		code = st.Code()
	case read:
		code = e.Code
	}
	switch code {
	case codes.OK, codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted, codes.Canceled:
		return "", false
	case codes.Unknown, codes.Internal:
		return "Unknown or Internal", true
	}
	return code.String(), true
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
		if e.Reason != remote.ReasonInactiveEffect && e.Reason != remote.ReasonInactive && e.Reason != remote.ReasonUnknown {
			return fmt.Sprintf(f, r.m.ID) // never echo a reason outside the closed list
		}
	}
	return fmt.Sprintf(f+" (%s)", r.m.ID, e.Reason)
}

// identityReason admits only the three forms the kernel side writes for
// row 4 of ADR-061 decision 52. An arbitrary dial error is not a verdict.
func identityReason(id, text string) bool {
	tail, ok := strings.CutPrefix(text, "the peer at the endpoint of "+id+" ")
	return ok && regexp.MustCompile(`^(did not complete the TLS handshake|refused the kernel's certificate [0-9a-f]{64}|is not the pinned instance: expected [0-9a-f]{64}, saw [0-9a-f]{64})$`).MatchString(tail)
}

// Only Apply and the tracked session it starts report to this mount. The
// kernel ends both before another activation can reuse the value.
func (r *row) tell(said string) {
	if r.o.Report != nil && r.c.Std().Err() == nil {
		r.o.Report(said)
	}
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
	if step != "dial" { // a dial reports separately, without local paths
		r.tell(said)
	}
	r.log.Error("the handshake or the session with a remote instance failed: the proxy fails", "step", step, "endpoint", s.endpoint,
		"reason", said, "error", strconv.Quote(why.Error()))
	return failure{said, why}
}

// frameRest is more than a frame of the kernel adds to the config that it carries: the id
// and the re of the frame, the tag and the length of its message, the activation id and
// the generation of an Activate, and the tag and the length of the config, 118 bytes at
// most.
const frameRest = 128

// oversize is the refusal of config, the row's config, where it leaves no room in a frame
// for the rest of the Activate or the UpdateConfig that carries it, or "". The transport
// of the kernel side refuses its own frame over the bound with bound, which the proxy
// would read as a bound that the instance passed, row 5 of ADR-061 decision 52, so the
// proxy fails first, naming the config (ADR-041 decision 19, its note of 2026-12-01).
func (r *row) oversize(config []byte) string {
	if len(config) <= remote.MessageBytes-frameRest {
		return ""
	}
	return fmt.Sprintf("the config of %s, of %d bytes, is larger than a frame of the remote protocol carries, 4 MiB", r.m.ID, len(config))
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
