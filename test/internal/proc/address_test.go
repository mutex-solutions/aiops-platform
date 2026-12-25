// SPDX-License-Identifier: Apache-2.0

package proc

import (
	"net"
	"slices"
	"testing"
)

// The port of an address goes to who names it, as often as they like, and to nobody else.
func TestAddressIsHeld(t *testing.T) {
	var held []string
	for range 300 {
		held = append(held, Address(t))
	}
	for range 2 {
		l, err := net.Listen("tcp", held[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := net.Listen("tcp", held[0]); err == nil {
			t.Error("two listeners have one address")
		}
		_ = l.Close()
	}
	server, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	for range 1000 {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		c, err := net.Dial("tcp", server.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		for _, taken := range []string{l.Addr().String(), c.LocalAddr().String()} {
			if slices.Contains(held, taken) {
				t.Errorf("another socket has the held address %s", taken)
			}
		}
	}
}
