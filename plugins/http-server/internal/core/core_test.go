// SPDX-License-Identifier: Apache-2.0

package core

import (
	"log/slog"
	"net"
	nethttp "net/http"
	"testing"
	"testing/synctest"
	"time"
)

// one is a listener that has one connection.
type one struct {
	net.Listener
	conns chan net.Conn
}

func (l one) Accept() (net.Conn, error) {
	if c, ok := <-l.conns; ok {
		return c, nil
	}
	return nil, net.ErrClosed
}

func (one) Close() error { return nil }

// A client that keeps its connection and sends nothing more loses it after idleWait.
func TestAnIdleConnectionEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, conn := net.Pipe()
		defer client.Close()
		l := one{conns: make(chan net.Conn, 1)}
		l.conns <- conn
		close(l.conns)
		_ = server(nethttp.NotFound, slog.New(slog.DiscardHandler)).Serve(l)
		answered := false
		begun, b := time.Now(), make([]byte, 1024)
		go func() { _, _ = client.Write([]byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n")) }()
		_ = client.SetReadDeadline(begun.Add(time.Hour))
		for {
			n, err := client.Read(b)
			if answered = answered || n > 0; err != nil {
				break
			}
		}
		if took := time.Since(begun); !answered || took != idleWait {
			t.Errorf("the connection answered: %t, and ended after %s; want %s", answered, took, idleWait)
		}
	})
}
