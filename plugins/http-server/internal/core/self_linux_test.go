// SPDX-License-Identifier: Apache-2.0

package core

import (
	"io"
	"net"
	"strconv"
	"testing"
	"time"
)

// The host %self lets in what comes from the address that it dialled, as the port forwarder of rootless
// Podman does from inside the container, whichever address of the container that is. Any other source is
// closed with no byte read or written, and nobody accepts it (ADR-047 decision 32, the note of 2026-12-25).
func TestAListenerForThisHostAlone(t *testing.T) {
	ln, err := open("%self:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("in"))
			c.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	asks := func(from, to net.IP) string {
		d := net.Dialer{Timeout: 5 * time.Second, LocalAddr: &net.TCPAddr{IP: from}}
		c, err := d.Dial("tcp", net.JoinHostPort(to.String(), strconv.Itoa(port)))
		if err != nil {
			return err.Error()
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		b, _ := io.ReadAll(c)
		return string(b)
	}
	// Addresses of the loopback alone: a host that masquerades for its containers, as one with Docker does,
	// changes the source of what it sends from the address of a bridge to itself.
	for _, ip := range []net.IP{net.IPv4(127, 0, 0, 1), net.IPv4(127, 0, 0, 2), net.IPv4(127, 1, 2, 3)} {
		if got := asks(ip, ip); got != "in" {
			t.Errorf("a process of this host is not let in at %s: %q", ip, got)
		}
	}
	// Two addresses of the loopback stand in for an instance and the container that it dials.
	if got := asks(net.IPv4(127, 0, 0, 1), net.IPv4(127, 0, 0, 2)); got != "" {
		t.Errorf("another source got %q; want the connection closed with nothing in it", got)
	}
}
