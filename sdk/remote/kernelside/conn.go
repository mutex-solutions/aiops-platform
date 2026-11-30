// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"google.golang.org/grpc"

	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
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
}

// Over is the seam of ADR-044 decision 32: the kernel side over cc, a connection that its
// caller made and that the kernel side closes when the session ends (the addition of
// 2026-11-30 under ADR-041 decision 35). The handshake bound of t runs from this call.
func Over(cc *grpc.ClientConn, t Timings) *Conn {
	return &Conn{cc: cc, t: t.Resolve(), start: time.Now()}
}

// Handshake exchanges Hello and opens the session of the highest common major (ADR-041
// decisions 2, 3, 16 and 19). It is a stub.
func (c *Conn) Handshake(ctx context.Context, p Peer) error {
	return errors.New("kernelside: the handshake is not written")
}

// pick returns the highest major that both lists hold (ADR-041 decision 3). It is a stub.
func pick(kernel, plugin []uint32) (uint32, bool) { return 0, false }

// Close closes the connection.
func (c *Conn) Close() error { return c.cc.Close() }
