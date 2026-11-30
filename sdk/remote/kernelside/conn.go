// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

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
	// ErrClosed is a session that Deactivate or Close ended.
	ErrClosed = errors.New("kernelside: the session is closed")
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
	// that it refuses gets Bye with bound.
	ValidID func(id string) error
	// Verdict is the handshake entry of the gate (decision 7), run before any Activate.
	// A denial gets Bye with gate-check-3.
	Verdict func(ctx context.Context, id Identity) error
	// Register, Unregister and Callback are handed each such message that the kernel
	// side accepts (decisions 9, 13 and 19). An error refuses it with its status
	// (remote.StatusOf), so the proxy names its own checks; a nil Register or Unregister
	// accepts, and with no Callback a callback is answered unknown.
	Register   func(ctx context.Context, r *remotev0.Register) error
	Unregister func(ctx context.Context, effect uint64) error
	Callback   func(ctx context.Context, cb *remotev0.Callback) ([]byte, error)
	Log        *slog.Logger // slog.Default() when nil
}

// Identity is what the gate's handshake entry judges (ADR-041 decision 7).
type Identity struct {
	Kernel, Plugin []uint32 // the majors of the two Hello
	Digest         string   // Identify.manifest_digest
	Definitions    []string // Identify.definitions, each name@major.minor
}

// Conn is the kernel side of one connection: one Hello exchange, one session and at
// most one activation (ADR-041 decision 5).
type Conn struct {
	cc    *grpc.ClientConn
	t     Timings
	start time.Time
	p     Peer

	stream grpc.BidiStreamingClient[remotev0.KernelFrame, remotev0.PluginFrame]
	ctx    context.Context
	cancel context.CancelFunc
}

// Over is the seam of ADR-044 decision 32: the kernel side over cc, a connection that its
// caller made and that the kernel side closes when the session ends (the addition of
// 2026-11-30 under ADR-041 decision 35). The handshake bound of t runs from this call.
func Over(cc *grpc.ClientConn, t Timings) *Conn {
	return &Conn{cc: cc, t: t.Resolve(), start: time.Now()}
}

// Handshake exchanges Hello and opens the session of the highest common major (ADR-041
// decisions 2, 3 and 19). It is bounded by Timings.Handshake from Over, and by four
// fifths of what was left then of the deadline of ctx, the load deadline at load
// (decision 16); passing it is an error that matches context.DeadlineExceeded. A refusal
// is a *remote.Error that names its reason, and the connection is closed.
func (c *Conn) Handshake(ctx context.Context, p Peer) error {
	if p.Log == nil {
		p.Log = slog.Default()
	}
	c.p = p
	limit := c.start.Add(c.t.Handshake)
	if d, ok := ctx.Deadline(); ok {
		if at := c.start.Add(d.Sub(c.start) * 4 / 5); at.Before(limit) {
			limit = at
		}
	}
	hctx, cancel := context.WithDeadline(ctx, limit)
	defer cancel()
	err := c.handshake(hctx)
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		err = fmt.Errorf("kernelside: the handshake: %w", ctx.Err())
	case hctx.Err() != nil:
		err = fmt.Errorf("kernelside: the handshake passed its bound: %w", context.DeadlineExceeded)
	}
	c.Close()
	return err
}

// handshake runs the steps of Handshake and returns why it failed.
func (c *Conn) handshake(ctx context.Context) error {
	mine := &handshake.Hello{Majors: remote.Majors(), Kind: handshake.Kind_KERNEL,
		Diagnostics: map[string]string{"sdk": module, "sdkVersion": sdkVersion(), "release": c.p.Release}}
	peer, err := handshake.NewHandshakeClient(c.cc).Hello(ctx, mine)
	if err != nil {
		return statusErr(err, nil)
	}
	if err := c.checkHello(peer); err != nil {
		return err
	}
	major, ok := pick(mine.Majors, peer.Majors)
	if !ok {
		c.p.Log.Warn("kernelside: no common major", "plugin", c.p.Plugin, "kernel", fmt.Sprint(mine.Majors), "peer", fmt.Sprint(peer.Majors))
		return remote.Status{Code: codes.FailedPrecondition, Reason: remote.ReasonGateCheck3,
			Message: fmt.Sprintf("no common major: the kernel speaks %v, the plugin %v", mine.Majors, peer.Majors)}.Err()
	}
	return c.open(major)
}

// checkHello holds the Hello of the plugin to the bounds of ADR-041 decision 19 and to
// the kind PLUGIN. A refusal logs the peer, the bound and the size and nothing of the
// content; an accepted Hello is logged with each key and value quoted.
func (c *Conn) checkHello(h *handshake.Hello) error {
	refuse := func(bound string, size int) error {
		c.p.Log.Warn("kernelside: refused the Hello of a plugin", "plugin", c.p.Plugin, "target", c.cc.Target(), "bound", bound, "size", size)
		return remote.Status{Code: codes.ResourceExhausted, Reason: remote.ReasonBound,
			Message: fmt.Sprintf("a Hello over the bound of %s: %d", bound, size)}.Err()
	}
	switch {
	case proto.Size(h) > remote.HelloBytes:
		return refuse("4096 bytes", proto.Size(h))
	case len(h.Majors) > remote.HelloMajors:
		return refuse("16 majors", len(h.Majors))
	case len(h.Diagnostics) > remote.HelloDiagnostics:
		return refuse("8 diagnostics", len(h.Diagnostics))
	}
	keys := slices.Sorted(maps.Keys(h.Diagnostics))
	for _, k := range keys {
		if len(k) > remote.DiagnosticKey {
			return refuse("a key of 64 bytes", len(k))
		}
		if v := h.Diagnostics[k]; len(v) > remote.DiagnosticValue {
			return refuse("a value of 256 bytes", len(v))
		}
	}
	if h.Kind != handshake.Kind_PLUGIN {
		return remote.Status{Code: codes.InvalidArgument, Reason: remote.ReasonProtocol, Message: "a Hello of the kind " + h.Kind.String()}.Err()
	}
	var diag []string
	for _, k := range keys {
		diag = append(diag, strconv.Quote(k)+"="+strconv.Quote(h.Diagnostics[k]))
	}
	c.p.Log.Info("kernelside: the Hello of a plugin", "plugin", c.p.Plugin, "majors", fmt.Sprint(h.Majors), "diagnostics", strings.Join(diag, " "))
	return nil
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

// statusErr reads the error of a call as the status of ADR-041 decision 10, the reason
// from the trailer.
func statusErr(err error, trailer metadata.MD) error {
	s := status.Convert(err)
	st := remote.Status{Code: s.Code(), Message: s.Message()}
	if r := trailer.Get(remote.MetadataReason); len(r) > 0 {
		st.Reason = r[0]
	}
	return st.Err()
}

// Done is closed when the session has ended; Err then says why. It is a stub.
func (c *Conn) Done() <-chan struct{} { return nil }

// Err is nil while the session runs. Then it matches ErrLost for a lost session, is a
// *remote.Error for a session that a refusal or a bound ended, and matches ErrClosed
// after Deactivate or Close. It is a stub.
func (c *Conn) Err() error { return nil }

// Close closes the session and the connection.
func (c *Conn) Close() error {
	if c.cancel != nil {
		c.cancel()
	}
	return c.cc.Close()
}
