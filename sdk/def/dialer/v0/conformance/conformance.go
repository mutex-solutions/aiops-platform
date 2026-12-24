// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the dialer definition: a dial carries bytes both ways
// and outlives its context, and an address that the provider refuses is refused with
// ErrRefused (00-decisions.md §5.7; 07-c4-plugin-sdk.md §8.2). Each case mounts a provider of
// its own. The servers of the suite listen on 127.0.0.1, which the provider under test must
// dial.
package conformance

import (
	"bufio"
	"context"
	"errors"
	"net"
	"testing"

	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Mount mounts the provider under test on a root of its own.
type Mount func(t *testing.T) *Env

// Env is one mounted provider.
type Env struct {
	Root     *kernel.Root
	Provider *kernel.Fiber
	// Refused are the addresses, each a host:port, that the provider refuses as it is
	// mounted: at least one, and a name that resolves to such an address where the provider
	// resolves names.
	Refused []string
}

// Run runs the suite on the provider that mount mounts.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "dialer", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		for _, c := range []struct {
			name string
			run  func(*testing.T, *Env, dialer.Dialer)
		}{
			{"dialer.O1 a connection carries bytes both ways and outlives the context of its dial", carries},
			{"dialer.O2 a refused address is ErrRefused", refused},
			{"dialer.O3 a network other than TCP is ErrRefused", networks},
			{"dialer.O4 a dial that fails is no refusal", fails},
			{"dialer.O5 an ended context ends the dial", ended},
		} {
			rec.Run(t, c.name, func(t *testing.T) {
				env := mount(t)
				_, _, d := deftest.Consume(t, env.Root, dialer.Key)
				c.run(t, env, d)
			})
		}
	})
	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "dialer.G1 after release the key and calls fail with ErrInactive", func(t *testing.T) { released(t, mount(t)) })
		rec.Run(t, "dialer.G2 no side door", func(t *testing.T) {
			_, _, d := deftest.Consume(t, mount(t).Root, dialer.Key)
			if doors := deftest.SideDoors[dialer.Dialer](d); len(doors) > 0 {
				t.Fatalf("provided value methods outside the definition: %v", doors)
			}
		})
	})
}

// echo answers each line of one connection with that line.
func echo(t *testing.T) (address string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			if line, err := bufio.NewReader(c).ReadString('\n'); err == nil {
				_, _ = c.Write([]byte(line))
			}
			c.Close()
		}
	}()
	t.Cleanup(func() { l.Close(); <-done })
	return l.Addr().String()
}

func carries(t *testing.T, _ *Env, d dialer.Dialer) {
	for _, network := range []string{"tcp", "tcp4"} {
		ctx, cancel := context.WithCancel(t.Context())
		c, err := d.DialContext(ctx, network, echo(t))
		cancel()
		if err != nil {
			t.Fatalf("a dial over %s: %v", network, err)
		}
		if _, err := c.Write([]byte("ping\n")); err != nil {
			t.Error(err)
		}
		if got, err := bufio.NewReader(c).ReadString('\n'); got != "ping\n" {
			t.Errorf("read %q, %v over %s", got, err, network)
		}
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	}
}

func noConn(t *testing.T, what string, c net.Conn, err error) {
	t.Helper()
	if c != nil || err == nil {
		t.Errorf("%s = %v, %v; want an error and no connection", what, c, err)
	}
	if c != nil {
		c.Close()
	}
}

func refused(t *testing.T, env *Env, d dialer.Dialer) {
	if len(env.Refused) == 0 {
		t.Fatal("the mount names no refused address")
	}
	for _, a := range env.Refused {
		c, err := d.DialContext(t.Context(), "tcp", a)
		noConn(t, "a dial of "+a, c, err)
		if !errors.Is(err, dialer.ErrRefused) {
			t.Errorf("a dial of %s: %v, want ErrRefused", a, err)
		}
	}
}

func networks(t *testing.T, _ *Env, d dialer.Dialer) {
	for _, n := range []string{"udp", "ip4:icmp", "unix", ""} {
		c, err := d.DialContext(t.Context(), n, echo(t))
		noConn(t, "a dial over "+n, c, err)
		if !errors.Is(err, dialer.ErrRefused) {
			t.Errorf("a dial over %q: %v, want ErrRefused", n, err)
		}
	}
}

func fails(t *testing.T, _ *Env, d dialer.Dialer) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	c, err := d.DialContext(t.Context(), "tcp", l.Addr().String())
	noConn(t, "a dial of a closed port", c, err)
	if errors.Is(err, dialer.ErrRefused) {
		t.Errorf("a dial of a closed port: %v, want no ErrRefused", err)
	}
}

func ended(t *testing.T, _ *Env, d dialer.Dialer) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c, err := d.DialContext(ctx, "tcp", echo(t))
	noConn(t, "a dial under an ended context", c, err)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("a dial under an ended context: %v, want context.Canceled", err)
	}
}

func released(t *testing.T, env *Env) {
	_, c, d := deftest.Consume(t, env.Root, dialer.Key)
	deftest.Dispose(t, env.Root, env.Provider)
	if err := deftest.ReadError(func() { dialer.Key.Of(c) }); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("Key.Of after the release: %v, want ErrInactive", err)
	}
	conn, err := d.DialContext(t.Context(), "tcp", echo(t))
	noConn(t, "a dial after the release", conn, err)
	if !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("a dial after the release: %v, want ErrInactive", err)
	}
}
