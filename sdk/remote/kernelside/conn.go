// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/handshake"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// module is the module path of the kernel side, which Hello.diagnostics carries as sdk.
const module = "github.com/mutex-solutions/aiops-platform/sdk/remote"

var (
	// ErrLost is a session that ended without a Deactivate, or whose Pong was missing,
	// or that the kernel ended after an UpdateConfig was refused or not answered: the
	// proxy dials again (ADR-041 decisions 16 and 18).
	ErrLost = errors.New("kernelside: the session was lost")
	// ErrClosed is a session that Deactivate or Close ended, or whose stream ended with no
	// refusal once Deactivate had begun (decision 18).
	ErrClosed = errors.New("kernelside: the session is closed")
	// ErrNoSession is a dial that got no session: a Hello or a Session that the transport
	// refused with RESOURCE_EXHAUSTED and no reason, or with a reason that the kernel side
	// does not know (decision 10), or a session that the channel opened on another
	// connection than its Hello. The proxy dials again, and it counts no loss (ADR-041
	// decisions 2, 5, 61 and 65).
	ErrNoSession = errors.New("kernelside: the dial got no session")

	// errBound is a handshake that passed its bound (decision 16).
	errBound = fmt.Errorf("kernelside: the handshake passed its bound: %w", context.DeadlineExceeded)
)

// Peer is what the caller of the kernel side chose before the dial, from the row that the
// generation mounts (ADR-041 decision 6), and how it judges the plugin.
type Peer struct {
	Activation remote.ID // the activation id that Open carries
	Features   []string  // the kernel's feature names; none is defined at S2b
	Plugin     string    // the id of the kept manifest
	Version    string    // the version of the kept manifest
	Release    string    // the kernel's release, which Hello.diagnostics carries
	// ValidID checks Identify.plugin against the grammar of the manifest reader, which
	// the caller builds on boot (addition of 2026-11-30 under ADR-041 decision 35): an id
	// that it refuses gets Bye with bound. It runs inside the handshake bound, as the
	// verdict does, and its panic, or its runtime.Goexit, is the verdict's.
	ValidID func(id string) error
	// Verdict is the handshake entry of the gate (decision 7), run before any Activate.
	// A denial gets Bye with gate-check-3 and the text of its error, with U+FFFD for each
	// byte that is not valid UTF-8. It is inside the handshake bound, which its
	// ctx carries: a verdict that has not returned when the bound passes fails the
	// handshake (reading 8 of the addition of 2026-12-01 under decision 35). Its panic,
	// or its runtime.Goexit, which is never an admission, is raised again on the goroutine
	// that called Handshake, once the connection is closed, and logged when it comes after
	// the bound (the owner answers of 2026-12-04 on group 1, under decision 35).
	Verdict func(ctx context.Context, id Identity) error
	// Register, Unregister and Callback are handed each such message that the kernel
	// side accepts (decisions 9, 13 and 19). An error refuses it with its status
	// (remote.StatusOf), so the proxy names its own checks, and its text crosses with
	// U+FFFD for each byte that is not valid UTF-8; a nil Register or Unregister
	// accepts, and with no Callback a callback is answered unknown. An answer of Callback,
	// a payload or an error, that would make its Result pass 4 MiB is not sent: the
	// callback is answered with bound, and the session stays (decision 19 and its note of
	// 2026-12-02). They run on goroutines of the kernel side, the reader of the session
	// and one goroutine for each callback, which recover a panic of each, or of the
	// methods of the error that it returns, which remote.StatusOf calls, log its value
	// and its stack, and end the session with INTERNAL and no Bye, a refusal that fails
	// the proxy (the second owner answers of 2026-12-01 on group 1, under decision 35), as
	// a hook that calls runtime.Goexit does (the owner answers of 2026-12-04 on group 1).
	// The reader reads nothing while Register or Unregister runs, and calls them in the
	// order of the frames that they judge, so the Pong of the liveness check and the
	// answers wait behind them: each must return well within Timings.Pong, or a Pong that
	// waits past it loses the session (decision 16; the same answers).
	Register   func(ctx context.Context, r *remotev0.Register) error
	Unregister func(ctx context.Context, effect uint64) error
	Callback   func(ctx context.Context, cb *remotev0.Callback) ([]byte, error)
	// Logs is handed the data of each Logs frame of the activation, one OTLP LogsData that
	// the kernel side does not decode, from Activate to Deactivated or the end of the
	// session (decisions 8 and 9, their notes of 2026-12-23). A nil one drops them. It runs
	// on the reader of the session, as Register does, so it too must return well within
	// Timings.Pong, and its panic, or its runtime.Goexit, ends the session as theirs does.
	Logs func(ctx context.Context, data []byte)
	Log  *slog.Logger // slog.Default() when nil
}

// Identity is what the gate's handshake entry judges (ADR-041 decision 7).
type Identity struct {
	Kernel, Plugin []uint32 // the majors of the two Hello
	Digest         string   // Identify.manifest_digest
	Definitions    []string // Identify.definitions, each name@major.minor
}

// Conn is the kernel side of one connection: one Hello exchange, one session and at
// most one activation (ADR-041 decision 5). Handshake, Activate, UpdateConfig,
// Deactivate and Invoke run it.
type Conn struct {
	cc    *grpc.ClientConn
	t     Timings
	start time.Time
	p     Peer
	// files and pin are those of a connection of Dial: the paths that it read and the pin
	// that the session was opened with, which the session reads again every liveness
	// interval (revoked). A connection of Over has neither.
	files Files
	pin   []byte

	// The stream of the session, its context, which the hooks get, and its cancel, which
	// open publishes under mu once, and which the methods that Close runs read under it.
	stream grpc.BidiStreamingClient[remotev0.KernelFrame, remotev0.PluginFrame]
	ctx    context.Context
	cancel context.CancelFunc

	// sending is the lock of the stream's sends, of next and of last, a channel of one, so
	// that a step gives up its wait for it at its own deadline (lock).
	sending chan struct{}
	next    uint64 // the id of the last frame sent
	last    bool   // Bye was sent, or the kernel's side closed: no frame follows

	mu       sync.Mutex
	re       uint64              // the id of Identify, until Activate answers it
	active   bool                // the activation is ACTIVE on the wire
	logs     bool                // Logs are taken: active, and on until Deactivated
	top      uint64              // the highest effect id that the activation has sent,
	topped   bool                // once it has sent one
	held     map[uint64]struct{} // the effect ids that the activation holds
	asked    map[uint64]asked    // the requests that wait for their answers, by id
	inflight int                 // callbacks
	closing  bool                // Deactivate has begun: a stream that ends from then on is closed, not lost
	ending   bool
	err      error

	pong           chan *remotev0.PluginFrame
	recvDone, done chan struct{}
	claimed        chan struct{} // closed once the session ends, before its connection closes
}

// asked is a request of the kernel that waits for its answer: the kind of that answer,
// and where it goes.
type asked struct {
	kind string
	ch   chan *remotev0.PluginFrame
}

// Over is the seam of ADR-044 decision 32: the kernel side over cc, a connection that its
// caller made and that the kernel side closes when the session ends (the addition of
// 2026-11-30 under ADR-041 decision 35). The handshake bound of t runs from this call.
// Only this package, internal/remotesuite and test/remotewire may reference it
// (ADR-044 decision 37). The proxy uses Dial, which returns the same *Conn.
func Over(cc *grpc.ClientConn, t Timings) *Conn {
	return &Conn{cc: cc, t: t.Resolve(), start: time.Now(), sending: make(chan struct{}, 1), held: map[uint64]struct{}{}, asked: map[uint64]asked{},
		pong: make(chan *remotev0.PluginFrame, 1), recvDone: make(chan struct{}), done: make(chan struct{}), claimed: make(chan struct{})}
}

// Handshake exchanges Hello, opens the session of the highest common major, sends Open,
// checks Identify against the bounds and the kept manifest and runs the gate's verdict
// (ADR-041 decisions 2 to 7 and 19). It is bounded by Timings.Handshake from Over, and
// by four fifths of what was left then of the deadline of ctx, the load deadline at
// load (decision 16); passing it is an error that matches context.DeadlineExceeded, and
// an end of ctx before it is an error that matches the error of ctx. A refusal, and a
// broken rule of the plugin while it runs, is a *remote.Error that names its reason; a
// dial that got no session matches ErrNoSession; a session that the plugin ends while it
// runs, with no refusal, matches ErrLost, but for an Identify that came before that end,
// which is checked and judged as ever; and a Hello call, or the opening of the
// session, that the transport ends with any code but RESOURCE_EXHAUSTED and no reason
// that the kernel side knows is that status as remote.Status.Err reads it, as Err has it,
// UNAVAILABLE for an endpoint that cannot be reached, which is no refusal (decisions 10
// and 18); a Close while it runs, which ends a call in flight, is ErrClosed, as Err has it.
// On a connection of Dial a pin that is gone or replaced when the handshake passes ends
// the session with Bye with revoked, which it returns (decision 26). Whatever the end, a
// failed handshake closes the connection, within Timings.Pong of the bound where the Bye
// of the bound follows (stop). A field of its own
// that is not valid UTF-8, which the encoder of the transport would refuse, the release
// or a feature name, is refused before any send with an error that names the field, and
// the connection is closed (the owner answers of 2026-12-03 on group 1, under decision
// 35).
func (c *Conn) Handshake(ctx context.Context, p Peer) error {
	var refused error
	switch {
	case p.ValidID == nil || p.Verdict == nil:
		refused = errors.New("kernelside: a handshake needs the validator of the plugin id and the verdict of the gate")
	case !utf8.ValidString(p.Release):
		refused = errors.New("kernelside: the field aiops.remote.handshake.Hello.diagnostics, its value release, is not valid UTF-8")
	case slices.ContainsFunc(p.Features, func(f string) bool { return !utf8.ValidString(f) }):
		refused = errors.New("kernelside: the field aiops.remote.v0.Open.features is not valid UTF-8")
	}
	if refused != nil {
		c.Close()
		return refused
	}
	if p.Log == nil {
		p.Log = slog.Default()
	}
	c.p = p
	limit := bound(ctx, c.start, c.t.Handshake)
	hctx, cancel := context.WithDeadline(ctx, limit)
	defer cancel()
	// A panic of a function of the caller, ValidID or the verdict, or its runtime.Goexit,
	// which handshake raises again here, leaves once the connection is closed, so that the
	// tracked work that runs the proxy recovers it and no connection stays behind.
	returned := false
	defer func() {
		if !returned {
			c.Close()
		}
	}()
	bye, err := c.handshake(hctx)
	returned = true
	if err == nil {
		// A pin that went while the handshake ran, after the read of the dial, ends the
		// session here, as a liveness check would: the session stream has opened and the
		// verdict has run, and the Bye with revoked comes before any Activate, so no config
		// of the row reaches the instance (decision 26; ADR-063 decision 23).
		if st, gone := c.revoked(); gone {
			err, bye = st.Err(), &st
		}
	}
	switch cause := ctx.Err(); {
	case err == nil:
		go c.ping()
		return nil
	case cause == context.Canceled:
		err, bye = fmt.Errorf("kernelside: the handshake: %w", cause), nil
	case cause == context.DeadlineExceeded || hctx.Err() == context.DeadlineExceeded:
		// The proxy's hard stop can fire before the computed limit. Pass
		// the elapsed deadline to stop so it sends Bye asynchronously.
		err = errBound
		bye = &remote.Status{Code: codes.DeadlineExceeded, Message: "the handshake passed its bound"}
		limit = time.Now()
	case errors.Is(c.Err(), ErrClosed): // the close of the connection cut a call: no CANCELLED
		err = ErrClosed
	}
	c.stop(err, bye, limit)
	return c.broke(err)
}

// bound is the end of the handshake bound of a dial or a handshake that runs from start
// under ctx: d from start, or four fifths of what was left then of the deadline of ctx,
// the load deadline at load, where that comes first (decision 16).
func bound(ctx context.Context, start time.Time, d time.Duration) time.Time {
	limit := start.Add(d)
	if dl, ok := ctx.Deadline(); ok {
		left := dl.Sub(start) // four fifths of it are left less a fifth, which never overflows
		if at := start.Add(left - left/5); at.Before(limit) {
			limit = at
		}
	}
	return limit
}

// handshake runs the steps of Handshake. It returns the status of the Bye that ends the
// session, or nil where no Bye is sent, and why it failed.
func (c *Conn) handshake(ctx context.Context) (*remote.Status, error) {
	mine := &handshake.Hello{Majors: remote.Majors(), Kind: handshake.Kind_KERNEL,
		Diagnostics: map[string]string{"sdk": module, "sdkVersion": sdkVersion(), "release": c.p.Release}}
	var trailer metadata.MD
	var at peer.Peer
	// The answer decodes as emptypb.Empty, whose unknown fields keep the bytes as the
	// plugin sent them, which checkHello measures.
	raw := new(emptypb.Empty)
	if err := c.cc.Invoke(ctx, handshake.Handshake_Hello_FullMethodName, mine, raw, grpc.Trailer(&trailer), grpc.Peer(&at), grpc.MaxCallRecvMsgSize(remote.HelloBytes)); err != nil {
		// The transport of the kernel reads the answer before any code does: its receive
		// limit refuses, unread, a Hello over 4,096 bytes as encoded or once decompressed
		// (decision 19), and its decoder a Hello that it cannot read as a message, which
		// breaks the form of a Hello (decision 10). A plugin that sends either text in a
		// status of its own only fails its own proxy, as overrun has it.
		s := status.Convert(err)
		if size, ok := overrun(s, remote.HelloBytes); ok {
			return nil, c.refuseHello("4096 bytes", size)
		}
		if undecodable(s) {
			return nil, c.refuseUndecodable("a Hello")
		}
		return nil, refused(s, trailer, false)
	}
	theirs, err := c.checkHello(raw.ProtoReflect().GetUnknown())
	if err != nil {
		return nil, err
	}
	major, ok := pick(mine.Majors, theirs.Majors)
	if !ok {
		c.p.Log.Warn("kernelside: no common major", "plugin", c.p.Plugin, "kernel", fmt.Sprint(mine.Majors), "peer", fmt.Sprint(theirs.Majors))
		return nil, remote.Status{Code: codes.FailedPrecondition, Reason: remote.ReasonGateCheck3,
			Message: fmt.Sprintf("no common major: the kernel speaks %v, the plugin %v", mine.Majors, theirs.Majors)}.Err()
	}
	identify, err := c.open(ctx, major, &at)
	if err != nil {
		return nil, err
	}
	var f *remotev0.PluginFrame
	select {
	case f = <-identify:
	case <-c.claimed:
		// The reader hands an Identify on before it ends the session for an end of the
		// stream that follows it, so one that came is read, and its refusal is why.
		select {
		case f = <-identify:
		default:
			return nil, c.Err()
		}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	id := f.GetIdentify()
	c.mu.Lock()
	c.re = f.Id
	c.mu.Unlock()
	valid := c.call(ctx, "Peer.ValidID", func() error { return c.p.ValidID(id.Plugin) })
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if st, ok := c.checkIdentify(id, valid); !ok {
		return &st, st.Err()
	}
	err = c.call(ctx, "Peer.Verdict", func() error {
		return c.p.Verdict(ctx, Identity{Kernel: mine.Majors, Plugin: theirs.Majors, Digest: id.ManifestDigest, Definitions: id.Definitions})
	})
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case err != nil:
		st := remote.Status{Code: codes.FailedPrecondition, Reason: remote.ReasonGateCheck3, Message: err.Error()}
		return &st, st.Err()
	}
	// A session that ended while the verdict ran, as for a broken rule, is why.
	return nil, c.Err()
}

// call runs f, the function of the caller what, on a goroutine of its own, so that ctx,
// the handshake bound, cuts it, and returns its error, or that of ctx once ctx ends first.
// A panic of f, or its runtime.Goexit, which takes the form of a panic, is raised again on
// the caller's goroutine, where Handshake closes the connection before it leaves, so that
// the tracked work that runs the proxy recovers it; after the bound it is logged (reading
// 8 of the addition of 2026-12-01 and the owner answers of 2026-12-04 on group 1, under
// decision 35).
func (c *Conn) call(ctx context.Context, what string, f func() error) error {
	type outcome struct {
		err    error
		panic  any
		goexit bool
	}
	ch := make(chan outcome)
	go func() {
		v := outcome{goexit: true}
		defer func() {
			v.panic = recover()
			select {
			case ch <- v:
			case <-ctx.Done():
				if v.panic != nil || v.goexit {
					c.p.Log.Error("kernelside: a function of the caller panicked, or called runtime.Goexit, after the handshake bound",
						"plugin", c.p.Plugin, "function", what, "panic", fmt.Sprint(v.panic), "stack", string(debug.Stack()))
				}
			}
		}()
		v.err = f()
		v.goexit = false
	}()
	select {
	case v := <-ch:
		if v.panic != nil {
			panic(v.panic)
		}
		if v.goexit {
			runtime.Goexit()
		}
		return v.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// checkHello holds raw, the Hello of the plugin as received, to the bounds of ADR-041
// decision 19, measured on raw before it is decoded, and to the kind PLUGIN, and returns
// it decoded. A refusal logs the peer, the bound and the size and nothing of the content;
// an accepted Hello is logged with each key and value quoted. Bytes that do not decode, as
// a string that is not valid UTF-8, break the form of a Hello and are refused with
// protocol (decision 10).
func (c *Conn) checkHello(raw []byte) (*handshake.Hello, error) {
	if bound, size := remote.HelloBound(raw); bound != "" {
		return nil, c.refuseHello(bound, size)
	}
	h := new(handshake.Hello)
	if err := proto.Unmarshal(raw, h); err != nil {
		return nil, c.refuseUndecodable("a Hello")
	}
	if h.Kind != handshake.Kind_PLUGIN {
		return nil, remote.Status{Code: codes.InvalidArgument, Reason: remote.ReasonProtocol, Message: "a Hello of the kind " + h.Kind.String()}.Err()
	}
	var diag []string
	for _, k := range slices.Sorted(maps.Keys(h.Diagnostics)) {
		diag = append(diag, strconv.Quote(k)+"="+strconv.Quote(h.Diagnostics[k]))
	}
	c.p.Log.Info("kernelside: the Hello of a plugin", "plugin", c.p.Plugin, "majors", fmt.Sprint(h.Majors), "diagnostics", strings.Join(diag, " "))
	return h, nil
}

// refuseHello refuses the Hello of the plugin, over bound with size, and logs the peer,
// the bound and the size and nothing of the content (ADR-041 decision 19).
func (c *Conn) refuseHello(bound string, size int) error {
	c.p.Log.Warn("kernelside: refused the Hello of a plugin", "plugin", c.p.Plugin, "target", c.cc.Target(), "bound", bound, "size", size)
	return remote.Status{Code: codes.ResourceExhausted, Reason: remote.ReasonBound, Message: fmt.Sprintf("a Hello over the bound of %s: %d", bound, size)}.Err()
}

// refuseUndecodable refuses what, a Hello or a frame of the plugin, that does not decode
// with protocol, and logs the peer and the rule and nothing of the content (ADR-041
// decision 10).
func (c *Conn) refuseUndecodable(what string) error {
	rule := what + " that does not decode"
	c.p.Log.Warn("kernelside: refused a message of a plugin", "plugin", c.p.Plugin, "target", c.cc.Target(), "rule", rule)
	return remote.Status{Code: codes.InvalidArgument, Reason: remote.ReasonProtocol, Message: rule}.Err()
}

// checkIdentify holds Identify to the bounds of ADR-041 decision 19, the grammar of a
// plugin id among them, which valid, the error of Peer.ValidID, refuses, and to the kept
// manifest (decision 6).
func (c *Conn) checkIdentify(id *remotev0.Identify, valid error) (remote.Status, bool) {
	bound := func(what string, size int) (remote.Status, bool) {
		c.p.Log.Warn("kernelside: refused the Identify of a plugin", "plugin", c.p.Plugin, "target", c.cc.Target(), "bound", what, "size", size)
		return remote.Status{Code: codes.ResourceExhausted, Reason: remote.ReasonBound, Message: fmt.Sprintf("an Identify over the bound of %s: %d", what, size)}, false
	}
	if valid != nil {
		return bound("the grammar of a plugin id", len(id.Plugin))
	}
	if len(id.Version) > remote.VersionBytes {
		return bound("a version of 64 bytes", len(id.Version))
	}
	for _, l := range []struct {
		what  string
		names []string
	}{{"definitions", id.Definitions}, {"feature names", id.Features}} {
		if len(l.names) > remote.IdentifyNames {
			return bound("64 "+l.what, len(l.names))
		}
		for _, n := range l.names {
			if len(n) > remote.NameBytes {
				return bound("128 bytes of each of the "+l.what, len(n))
			}
		}
	}
	if id.Plugin != c.p.Plugin || id.Version != c.p.Version {
		c.p.Log.Warn("kernelside: an Identify that differs from the kept manifest", "target", c.cc.Target(),
			"plugin", strconv.Quote(c.p.Plugin), "sent", strconv.Quote(id.Plugin), "version", strconv.Quote(c.p.Version), "sentVersion", strconv.Quote(id.Version))
		return remote.Status{Code: codes.InvalidArgument, Reason: remote.ReasonProtocol, Message: "an Identify that differs from the kept manifest"}, false
	}
	return remote.Status{}, true
}

// pick returns the highest major that both lists hold (ADR-041 decision 3).
func pick(kernel, plugin []uint32) (uint32, bool) {
	best, ok := uint32(0), false
	for _, m := range plugin {
		if slices.Contains(kernel, m) && (!ok || m > best) {
			best, ok = m, true
		}
	}
	return best, ok
}

// sdkVersion is the version of this module that the build information of the binary
// records.
func sdkVersion() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	if bi.Main.Path == module {
		return bi.Main.Version
	}
	for _, d := range bi.Deps {
		if d.Path == module {
			return d.Version
		}
	}
	return ""
}

// textBytes bounds the text of a status that a plugin sends, which is logged and stored.
const textBytes = 4096

// statusErr reads the end of a call as the status of ADR-041 decision 10: a status with
// a reason of its trailer that the kernel side knows is that refusal of the plugin, and
// a message over the bound that a size limit of the transport of the kernel side refused
// is bound (decision 19 and its note of 2026-12-01); any other end is the status that the
// call ended with, and a reason that the kernel side does not know is read as none. The
// text is cut at textBytes, and what no text column of a store takes, a NUL and bytes that
// are not UTF-8, is U+FFFD.
func statusErr(err error, trailer metadata.MD) error {
	s := status.Convert(err)
	text := s.Message()[:min(len(s.Message()), textBytes)]
	text = strings.ToValidUTF8(strings.ReplaceAll(text, "\x00", "\uFFFD"), "\uFFFD")
	text = strings.ToValidUTF8(text[:min(len(text), textBytes)], "")
	st := remote.Status{Code: s.Code(), Message: text}
	if r := trailer.Get(remote.MetadataReason); len(r) > 0 && known(r[0]) {
		st.Reason = r[0]
	} else if _, ok := overrun(s, remote.MessageBytes); ok {
		st.Reason = remote.ReasonBound
	}
	return st.Err()
}

// known says whether reason is one of the closed list of decision 10 that the kernel side
// knows. The list grows by addition, and a receiver that does not know a reason, or gets
// none, acts on the code alone, so the kernel side reads any other reason as none.
func known(reason string) bool {
	switch reason {
	case remote.ReasonInactiveEffect, remote.ReasonInactive, remote.ReasonGateCheck9, remote.ReasonGateCheck3,
		remote.ReasonBound, remote.ReasonUnknown, remote.ReasonProtocol, remote.ReasonRevoked:
		return true
	}
	return false
}

// refused reads the end of the Hello call, or of a session that framed says carried a
// frame of the plugin, as statusErr does, but RESOURCE_EXHAUSTED with no reason that the
// kernel side knows before any frame, and no frame over the bound, is a refusal of the
// transport, a dial that got no session (decisions 61 and 65).
func refused(s *status.Status, trailer metadata.MD, framed bool) error {
	err := statusErr(s.Err(), trailer)
	if e := (*remote.Error)(nil); s.Code() == codes.ResourceExhausted && !framed && errors.As(err, &e) && e.Reason == "" {
		return fmt.Errorf("%w: %s", ErrNoSession, s.Message())
	}
	return err
}

// overrun says whether s is the refusal of a message over limit by a size limit of the
// transport, in a text of grpc-go v1.82.1, and returns its size: the send limit of the
// kernel side, or the receive limit of either side, as encoded or once decompressed by a
// registered compressor, which reads one byte past the limit and names no size. A receive
// limit refuses the message before any code reads it, and gRPC writes that status itself,
// so sdk/remotehost cannot add the reason bound to it. A peer that sends the same text
// only fails its own proxy, as a bound does. The texts are no API of grpc-go: the cases of
// each, run at the version that the register pins, show a change at a bump.
func overrun(s *status.Status, limit int) (size int, ok bool) {
	var l int
	for _, f := range []string{"grpc: received message larger than max (%d vs. %d)", "trying to send message larger than max (%d vs. %d)"} {
		if n, err := fmt.Sscanf(s.Message(), f, &size, &l); n == 2 && err == nil {
			return size, l == limit && s.Code() == codes.ResourceExhausted
		}
	}
	n, err := fmt.Sscanf(s.Message(), "grpc: received message after decompression larger than max %d", &l)
	return limit + 1, n == 1 && err == nil && l == limit && s.Code() == codes.ResourceExhausted
}

// undecodable says whether s ends a call whose answer the kernel's transport refused on
// receipt, as gRPC writes it: unread, or of a form it does not take (the owner answers of
// 2026-12-04 on group 1 and the second of that date). The texts are no API of grpc-go: the
// cases of each, run at the version that the register pins, show a change at a bump.
func undecodable(s *status.Status) bool {
	return s.Code() == codes.Internal && slices.ContainsFunc([]string{"failed to unmarshal the received message", "compressed flag set with identity or empty encoding", "Decompressor is not installed for grpc-encoding ",
		"received unexpected payload format ", "failed to decompress the ", "failed to read decompressed data: "}, func(t string) bool { return strings.HasPrefix(s.Message(), "grpc: "+t) })
}

// sameConn says whether the peer of the session is the connection of the Hello, by the
// two addresses of the transport. Where they do not tell two connections apart, as on a
// Unix socket, it holds.
func sameConn(hello, session *peer.Peer) bool {
	name := func(a net.Addr) string {
		if a == nil {
			return ""
		}
		return a.Network() + " " + a.String()
	}
	return name(hello.Addr) == name(session.Addr) && name(hello.LocalAddr) == name(session.LocalAddr)
}

// Done is closed when the session has ended; Err then says why.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Err is nil while the session runs, and then says why it ended:
//   - ErrLost for a lost session: its stream ended with no refusal before Deactivate
//     began, during the handshake too, its Pong was missing, or its UpdateConfig was
//     refused or not answered;
//   - ErrNoSession for a dial that got no session;
//   - a *remote.Error that names its reason for a refusal, a bound or a broken rule, and
//     one with INTERNAL for a panic of a hook of the caller;
//   - ErrClosed after Deactivate or Close;
//   - for a handshake that passed its bound an error that matches
//     context.DeadlineExceeded, and for one whose ctx ended an error that matches the
//     error of ctx;
//   - for a Hello call, or the opening of the session, that the transport ended with any
//     code but RESOURCE_EXHAUSTED and no reason that the kernel side knows, that status
//     as remote.Status.Err reads it: a *remote.Error with that code and no reason,
//     UNAVAILABLE for an endpoint that cannot be reached, which is no refusal (ADR-041
//     decisions 10 and 18), or a plain error with the text for UNKNOWN and INTERNAL;
//   - for a session that Activate ended, the status of its Bye as remote.Status.Err reads
//     it: the plugin's status for an Activated with an error, a plain error with the text
//     for UNKNOWN and INTERNAL; DEADLINE_EXCEEDED, which matches context.DeadlineExceeded,
//     for no Activated within the deadline; or CANCELLED, which matches context.Canceled,
//     for a context that the caller cancelled.
func (c *Conn) Err() error { c.mu.Lock(); defer c.mu.Unlock(); return c.err }

// Close ends the session with no Bye and closes the connection. It may be called from any
// goroutine, while Handshake runs too.
func (c *Conn) Close() error { c.stop(ErrClosed, nil, time.Time{}); return nil }

// stop is end for a caller of the kernel side, which returns once the connection is
// closed, also where the session already ends. The Bye of a step whose bound, by, has
// passed goes as broken sends its own, within Timings.Pong on a goroutine of its own,
// so that it is not cut at once (decisions 10 and 17): stop returns at once, with the
// session ended, and the connection closes once the plugin has ended its side, or
// Timings.Pong after the bound.
func (c *Conn) stop(why error, bye *remote.Status, by time.Time) {
	re, ok := c.claim(why)
	c.mu.Lock()
	late := ok && bye != nil && c.stream != nil && !time.Now().Before(by)
	c.mu.Unlock()
	switch {
	case late:
		go c.finish(re, bye, time.Now().Add(c.t.Pong))
	case ok:
		c.finish(re, bye, by)
	default:
		c.wait(by)
	}
}

// wait returns once a session that another caller ends has closed its connection, and
// cuts at by the wait for the plugin to end its side, so that no step waits past its own
// deadline (reading 2 of the addition of 2026-12-01 under decision 35).
func (c *Conn) wait(by time.Time) {
	c.mu.Lock()
	cancel := c.cancel
	c.mu.Unlock()
	if cancel != nil {
		defer time.AfterFunc(time.Until(by), cancel).Stop()
	}
	<-c.done
}

// broke is why the session ended where a refusal, a bound, a broken rule or a panic of
// a hook of the caller ended it, which fails the proxy whatever the step that waited saw
// after (decision 18), and err otherwise. A refusal names a reason that the kernel side
// knows: one with another reason, as an Activated may carry, is read on its code alone.
func (c *Conn) broke(err error) error {
	var e *remote.Error
	if why := c.Err(); errors.As(why, &e) && (known(e.Reason) || e.Code == codes.Internal) {
		return why
	}
	return err
}

// end ends the session once, for why: it sends Bye with bye unless bye is nil, waits
// until by for the plugin to end its side, so that the plugin reads the Bye, and closes
// the connection. A second call returns at once, so that the reader, which the first
// may wait for, ends.
func (c *Conn) end(why error, bye *remote.Status, by time.Time) {
	if re, ok := c.claim(why); ok {
		c.finish(re, bye, by)
	}
}

// claim marks the session as ending for why, unless it already ends, and returns the re
// of its Bye.
func (c *Conn) claim(why error) (uint64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ending {
		return 0, false
	}
	c.ending, c.active, c.logs, c.err = true, false, false, why
	close(c.claimed)
	return c.re, true
}

// finish is the rest of end, once claim has marked the session.
func (c *Conn) finish(re uint64, bye *remote.Status, by time.Time) {
	c.mu.Lock()
	stream, ctx, cancel := c.stream, c.ctx, c.cancel
	c.mu.Unlock()
	if stream != nil {
		if bye != nil {
			c.send(&remotev0.KernelFrame{Re: re, Message: &remotev0.KernelFrame_Bye{Bye: &remotev0.Bye{Status: wire(*bye)}}}, by)
		}
		// The cut at by runs from before the lock of the stream's sends, so that a send that
		// holds it past by is cut there too and the end waits for no frame past it.
		cut := time.AfterFunc(time.Until(by), cancel)
		c.sending <- struct{}{}
		c.last = true
		stream.CloseSend()
		<-c.sending
		select {
		case <-c.recvDone:
		case <-ctx.Done():
		}
		cut.Stop()
		cancel()
	}
	// The state of the connection is Shutdown from the start of its Close, and no call is
	// made on it after that. Close then has grpc-go write a GOAWAY and wait up to 5 s for
	// its writer before it closes the socket, which a plugin process that has stopped
	// holds that long once its socket buffers are full, so that wait runs on a goroutine
	// of its own and no step waits for it past its deadline (decision 17; reading 2 of the
	// addition of 2026-12-01 under decision 35).
	go c.cc.Close()
	for s := c.cc.GetState(); s != connectivity.Shutdown; s = c.cc.GetState() {
		c.cc.WaitForStateChange(context.Background(), s)
	}
	close(c.done)
}

// send sends f as the next frame of the kernel, within Timings.Pong, and by by unless by
// is zero, its wait for the lock of the stream's sends included: a frame cut at by, or not
// sent since it waited for that lock until by, is an error that matches
// context.DeadlineExceeded. No frame follows Bye, and none is sent once the stream's
// context has ended.
func (c *Conn) send(f *remotev0.KernelFrame, by time.Time) error {
	_, err := c.request(f, "", by, nil, false)
	return err
}

// request is send for f, a request whose answer is a frame of the kind that kind names,
// and returns the channel that gets that answer: the frame of that kind whose re is the
// id of f (decision 8). The request waits from before f is sent. missed, unless it is nil,
// is why the session ends where by cuts f: the cut marks the session as ending for it
// before it cancels the stream, so that the reader does not take that end for a lost
// session before the step that sends f ends it (reading 1 of the addition of 2026-12-01
// under decision 35; decisions 16 and 18). fit marks f as the Result that answers a
// Callback, which request measures.
func (c *Conn) request(f *remotev0.KernelFrame, kind string, by time.Time, missed error, fit bool) (<-chan *remotev0.PluginFrame, error) {
	if !c.lock(by) {
		return nil, fmt.Errorf("kernelside: a frame not sent by its deadline, which the send of another frame held: %w", context.DeadlineExceeded)
	}
	defer func() { <-c.sending }()
	c.mu.Lock()
	stream, ctx, cancel := c.stream, c.ctx, c.cancel
	c.mu.Unlock()
	if c.last || stream == nil {
		return nil, ErrClosed
	}
	// A stream whose context has ended, at a cut or at the end of the session, sends no
	// frame, so f is neither measured nor handed to it: a frame that waited for the lock
	// gives it up at once, and the end that waits behind it closes its side by its
	// deadline (reading 9 of the addition of 2026-12-01 under decision 35).
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("kernelside: a frame not sent on a stream that has ended: %w", err)
	}
	c.next++
	f.Id = c.next
	// A Result that answers a Callback, which the caller's answer, a payload or the text of
	// an error, would make pass 4 MiB with the id it is sent with, is sent with bound and
	// no payload, and the session stays (decision 19 and its note of 2026-12-02). Any other
	// frame over the bound meets the send limit of the stream, which ends the session with
	// bound (its note of 2026-12-01).
	if r := f.GetResult(); fit && r != nil {
		if n := proto.Size(f); n > remote.MessageBytes {
			r.Payload, r.Status = nil, wire(remote.Status{Code: codes.ResourceExhausted, Reason: remote.ReasonBound,
				Message: fmt.Sprintf("a Result of %d bytes, over the bound of %d", n, remote.MessageBytes)})
		}
	}
	_, c.last = f.Message.(*remotev0.KernelFrame_Bye)
	var answer chan *remotev0.PluginFrame
	if kind != "" {
		answer = make(chan *remotev0.PluginFrame, 1)
		c.mu.Lock()
		c.asked[f.Id] = asked{kind, answer}
		c.mu.Unlock()
	}
	// A plugin that reads nothing for Timings.Pong is gone, as one whose Pong does not
	// come is, and no frame is sent past the deadline of the step that sends it (decisions
	// 16 and 17): either cancels the stream, which ends the session. The cut at the
	// deadline of the step ends it for missed, and the cut at Timings.Pong as lost.
	wait, own := c.t.Pong, false
	if left := time.Until(by); !by.IsZero() && left < wait {
		wait, own = left, true
	}
	var cut atomic.Bool
	t := time.AfterFunc(wait, func() {
		cut.Store(true)
		re, ending := uint64(0), false
		if own && missed != nil {
			re, ending = c.claim(missed)
		}
		cancel()
		if ending { // no Bye: the stream has ended
			c.finish(re, nil, by)
		}
	})
	defer t.Stop()
	err := stream.Send(f)
	if err != nil && own && cut.Load() {
		return answer, fmt.Errorf("kernelside: a frame not sent by its deadline: %w", context.DeadlineExceeded)
	}
	return answer, err
}

// lock takes the lock of the stream's sends, at once where it is free, and gives up at by
// unless by is zero: each frame that the kernel writes is cut at the first of the deadline
// of its step and Timings.Pong, so a step waits for the send of another frame no longer
// than its own deadline (reading 9 of the addition of 2026-12-01 under decision 35).
func (c *Conn) lock(by time.Time) bool {
	select {
	case c.sending <- struct{}{}:
		return true
	default:
	}
	var expired <-chan time.Time
	if !by.IsZero() {
		t := time.NewTimer(time.Until(by))
		defer t.Stop()
		expired = t.C
	}
	select {
	case c.sending <- struct{}{}:
		return true
	case <-expired:
		return false
	}
}

// wire is st as the message Status, whose string fields hold valid UTF-8 alone, or the
// frame that carries it fails its encoding and ends the session: each byte of the reason
// or the text that is not valid UTF-8 is written as U+FFFD, as grpc-go writes the message
// of the status of a call, so that the text of an error crosses as the message of its
// status (decision 10).
func wire(st remote.Status) *remotev0.Status {
	return &remotev0.Status{Code: uint32(st.Code), Reason: valid(st.Reason), Message: valid(st.Message)}
}

// valid is s with each byte that is not valid UTF-8 written as U+FFFD: a range over a
// string yields U+FFFD for each such byte, and strings.Map returns s when it changes none.
func valid(s string) string { return strings.Map(func(r rune) rune { return r }, s) }
