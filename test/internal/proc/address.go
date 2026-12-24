// SPDX-License-Identifier: Apache-2.0

package proc

import (
	"fmt"
	"syscall"
	"testing"
)

// Address returns an address of the loopback for a listener that the test starts later, or more
// than once, and holds its port until the test ends: a port that is free at one moment may belong
// to any other socket of the machine at the next. A socket is bound to it that never listens.
// Beside that one the kernel gives the port to no listener on port 0 and to no connection. A
// listener that names it may have it, since both have SO_REUSEADDR, which net.Listen sets.
func Address(t testing.TB) string {
	t.Helper()
	syscall.ForkLock.RLock() // no child has it
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Close(fd) })
	if err = syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); err == nil {
		err = syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}})
	}
	if err != nil {
		t.Fatal(err)
	}
	at, err := syscall.Getsockname(fd)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("127.0.0.1:%d", at.(*syscall.SockaddrInet4).Port)
}
