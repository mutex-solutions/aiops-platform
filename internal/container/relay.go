// SPDX-License-Identifier: Apache-2.0

package container

import (
	"errors"
	"io"
	"net"
	"os/signal"
	"regexp"
	"strings"
	"time"
)

// The relay of a test store runs this program in a container: at relayPath, which
// publishStore binds it to, with relayFlag and the name of the store.
const (
	relayPath = "/aiops-store-relay"
	relayFlag = "--relay"
)

// Relay serves the relay of a test store where this process, by its arguments, is one: it
// returns false at once in any other, and the error that ended the relay otherwise. A
// program whose executable is a RelayBinary calls it before it reads its command line.
func Relay(args []string) (bool, error) {
	if len(args) != 3 || args[0] != relayPath || args[1] != relayFlag {
		return false, nil
	}
	signal.Reset() // a launcher that has taken the signals does not read them here
	port, err := relayPort(args[2])
	if err != nil {
		return true, err
	}
	l, err := net.Listen("tcp4", ":"+port)
	if err != nil {
		return true, err
	}
	defer l.Close()
	return true, forwardStore(l.(*net.TCPListener), net.JoinHostPort(args[2], port))
}

// relayPort is the port of the store named store, whose name holds its engine. The only
// upstream is that generated name on this run's internal network: clients cannot select
// a destination, and Docker publishes on loopback.
func relayPort(store string) (string, error) {
	for _, e := range engines {
		if id, ok := strings.CutPrefix(store, "aiops-store-"+e.label+"-"); ok && regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(id) {
			return e.port, nil
		}
	}
	return "", errors.New("invalid store name")
}

func forwardStore(l *net.TCPListener, upstream string) error {
	limit := make(chan struct{}, 2*databaseConnections) // beyond it the database has refused, by an error that names its limit
	for {
		client, err := l.AcceptTCP()
		if err != nil {
			return err
		}
		select {
		case limit <- struct{}{}:
			go func() {
				defer func() { <-limit }()
				relayConnection(client, upstream)
			}()
		default:
			_ = client.Close()
		}
	}
}

func relayConnection(client *net.TCPConn, upstream string) {
	defer client.Close()
	conn, err := net.DialTimeout("tcp4", upstream, 5*time.Second)
	if err != nil {
		return
	}
	defer conn.Close()
	server := conn.(*net.TCPConn)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, err := io.Copy(server, client); err != nil {
			_ = server.Close()
		}
		_ = server.CloseWrite()
	}()
	_, _ = io.Copy(client, server)
	_ = client.CloseWrite()
	_ = client.CloseRead()
	_ = server.SetWriteDeadline(time.Now())
	<-done
}
