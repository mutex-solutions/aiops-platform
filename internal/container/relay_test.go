// SPDX-License-Identifier: Apache-2.0

package container

import (
	"bytes"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

// The relay takes its port from the engine that the generated name of the store holds, and
// serves nothing else; any other program that calls Relay goes on.
func TestRelayPortFollowsTheStore(t *testing.T) {
	id := NewStoreOwner()[:16]
	for name, want := range map[string]string{
		"aiops-store-postgres-" + id: "5432", "aiops-store-object-store-" + id: "8333",
		"aiops-store-queue-" + id: "", "aiops-store-postgres-" + id + "x": "", "aiops-store-postgres-" + id[1:]: "",
		"db.example": "", "aiops-store-" + id: "", "aiops-store-postgres-" + id + ":22": "",
	} {
		if port, err := relayPort(name); port != want || (err == nil) != (want != "") {
			t.Errorf("relayPort(%q) = %q, %v; want %q", name, port, err, want)
		}
	}
	for _, args := range [][]string{{"aiopsctl"}, {"aiopsctl", "--relay", "aiops-store-postgres-" + id}, {"/aiops-store-relay"}, {"/aiops-store-relay", "plugin", "check"}} {
		if served, err := Relay(args); served || err != nil {
			t.Errorf("Relay(%q) = %t, %v", args, served, err)
		}
	}
	if served, err := Relay([]string{"/aiops-store-relay", "--relay", "db.example"}); !served || err == nil {
		t.Errorf("a relay to another name = %t, %v", served, err)
	}
}

func TestRelayPreservesConcurrentStreamsAndHalfClose(t *testing.T) {
	listen := func() *net.TCPListener {
		t.Helper()
		l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		return l
	}
	upstream, relay := listen(), listen()
	ended := make(chan error, 1)
	go func() { ended <- forwardStore(relay, upstream.Addr().String()) }()
	deadline := time.Now().Add(10 * time.Second)
	if err := upstream.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	// Accept both streams before responding, so a serial relay cannot pass.
	var clients, servers []*net.TCPConn
	for range 2 {
		client, err := net.DialTCP("tcp4", nil, relay.Addr().(*net.TCPAddr))
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		server, err := upstream.AcceptTCP()
		if err != nil {
			t.Fatal(err)
		}
		defer server.Close()
		for _, c := range []*net.TCPConn{client, server} {
			if err := c.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
		}
		clients, servers = append(clients, client), append(servers, server)
	}
	for i, client := range clients {
		payload := bytes.Repeat([]byte{0, byte(i), 255}, 65536)
		if _, err := client.Write(payload); err != nil {
			t.Fatal(err)
		}
		if err := client.CloseWrite(); err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(servers[i])
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("request %d: %d bytes, %v", i, len(got), err)
		}
		if _, err := servers[i].Write([]byte{byte(i)}); err != nil {
			t.Fatal(err)
		}
		if err := servers[i].CloseWrite(); err != nil {
			t.Fatal(err)
		}
		got, err = io.ReadAll(client)
		if err != nil || !bytes.Equal(got, []byte{byte(i)}) {
			t.Fatalf("response %d: %v, %v", i, got, err)
		}
	}
	if err := relay.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-ended:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("relay survived listener close")
	}
}

// The store answers for its own limit, by an error with a name: a relay that closes a connection
// that the store would take shows its client an end of file.
func TestRelayTakesEveryConnectionOfTheDatabase(t *testing.T) {
	listen := func() *net.TCPListener {
		l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		return l
	}
	upstream, relay := listen(), listen()
	go func() { _ = forwardStore(relay, upstream.Addr().String()) }()
	if err := upstream.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
		t.Fatal(err)
	}
	for i := range databaseConnections + 1 {
		client, err := net.DialTCP("tcp4", nil, relay.Addr().(*net.TCPAddr))
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		server, err := upstream.AcceptTCP()
		if err != nil {
			t.Fatalf("connection %d does not reach the store: %v", i+1, err)
		}
		defer server.Close()
	}
}
