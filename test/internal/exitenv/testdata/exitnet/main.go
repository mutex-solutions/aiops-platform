// SPDX-License-Identifier: Apache-2.0

// Command exitnet is the network side of the exit tests' environments, which the test
// builds static into an image that holds it alone:
//
//	exitnet forward <listen> <to>   accepts on listen and joins each connection to to
//	exitnet serve <listen> <dir>    serves the files under dir over HTTP
//	exitnet copies <dir>            serves only the exit's read-only OCI fixtures on loopback
//	exitnet stage                   copies the four pinned programs into a fresh fixture
//	exitnet pinned-daemon <args>    stages them and starts the private daemon
//	exitnet daemon <args>           starts the daemon of the S2a fixture
//	exitnet dial <address>...       prints each address and "connected" or why not
//	exitnet open <path>...          opens each fixture without reading its contents
//	exitnet resolve <name>...       reports the addresses of each name, or none
//	exitnet addresses <interface>   reports the named fixture interface and its addresses
//	exitnet hello <addr> plain|key  checks a test listener's first response
package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func main() {
	a := os.Args[1:]
	switch {
	case len(a) == 3 && a[0] == "forward":
		l, err := net.Listen("tcp", a[1])
		for err == nil {
			var c net.Conn
			if c, err = l.Accept(); err == nil {
				go join(c, a[2])
			}
		}
		fail(err)
	case len(a) == 3 && a[0] == "serve":
		fail(http.ListenAndServe(a[1], http.FileServer(http.Dir(a[2]))))
	case len(a) == 2 && a[0] == "copies":
		fail(copies(a[1]))
	case len(a) == 1 && a[0] == "stage":
		if err := stage(); err != nil {
			fail(err)
		}
	case len(a) > 1 && a[0] == "pinned-daemon":
		if err := stage(); err != nil {
			fail(err)
		}
		fail(daemon(a[1:]))
	case len(a) > 1 && a[0] == "daemon":
		fail(daemon(a[1:]))
	case len(a) > 1 && a[0] == "open":
		for _, path := range a[1:] {
			f, err := os.Open(path)
			if err != nil {
				fmt.Println(path, err)
				continue
			}
			f.Close()
			fmt.Println(path, "opened")
		}
	case len(a) == 2 && a[0] == "addresses":
		iface, err := net.InterfaceByName(a[1])
		if err != nil {
			fail(err)
		}
		addrs, err := iface.Addrs()
		if err != nil {
			fail(err)
		}
		fmt.Println(iface.Name)
		for _, addr := range addrs {
			ip, _, err := net.ParseCIDR(addr.String())
			if err != nil {
				fail(err)
			}
			fmt.Println(ip)
		}
	case len(a) > 1 && a[0] == "resolve":
		for _, name := range a[1:] {
			addrs, err := net.LookupHost(name)
			if err != nil || len(addrs) == 0 {
				fmt.Println(name, "none")
				continue
			}
			fmt.Println(name, strings.Join(addrs, " "))
		}
	case len(a) == 3 && a[0] == "hello" && (a[2] == "plain" || a[2] == "key"):
		if err := hello(a[1], a[2] == "key"); err != nil {
			fail(err)
		}
	case len(a) > 1 && a[0] == "dial":
		for _, addr := range a[1:] {
			c, err := net.DialTimeout("tcp", addr, 5*time.Second)
			if err == nil {
				c.Close()
				fmt.Println(addr, "connected")
				continue
			}
			fmt.Println(addr, err)
		}
	default:
		fail(fmt.Errorf("usage: exitnet forward <listen> <to> | serve <listen> <dir> | copies <dir> | stage | pinned-daemon <args> | daemon <args> | dial <address>... | open <path>... | addresses <interface> | resolve <name>... | hello <addr> plain|key"))
	}
}

// stage runs in the root of a fresh fixture. The inputs are read-only
// binds; the copies belong to this container, never to its image. The
// resolver already has a separate mount at bin/iptables.
func stage() error {
	for _, name := range []string{"dockerd", "containerd", "containerd-shim-runc-v2", "runc"} {
		if err := copyProgram(name); err != nil {
			return err
		}
	}
	return nil
}

func copyProgram(name string) error {
	src, err := os.Open(filepath.Join("pinned", name))
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(filepath.Join("bin", name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err = io.Copy(dst, src); err == nil {
		err = dst.Chmod(0o755)
	}
	return errors.Join(err, dst.Close())
}

// daemon readies the container it runs in, the first process of a privileged container,
// for a container runtime, and replaces itself with the program of args: on cgroup v2 it
// moves itself out of the container's root cgroup into a child, since a cgroup that
// holds a process enables no controller for its children, and enables each controller
// for them; and it makes the directories that a runtime writes under, which an image of
// a few programs on no base layer lacks.
func daemon(args []string) error {
	if b, err := os.ReadFile("/sys/fs/cgroup/cgroup.controllers"); err == nil {
		on := strings.Fields(string(b))
		for i := range on {
			on[i] = "+" + on[i]
		}
		if err := errors.Join(os.MkdirAll("/sys/fs/cgroup/init", 0o755),
			os.WriteFile("/sys/fs/cgroup/init/cgroup.procs", []byte(strconv.Itoa(os.Getpid())), 0),
			os.WriteFile("/sys/fs/cgroup/cgroup.subtree_control", []byte(strings.Join(on, " ")), 0)); err != nil {
			return err
		}
	}
	for _, d := range []string{"/etc", "/run", "/tmp", "/var/lib"} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	p, err := exec.LookPath(args[0])
	if err != nil {
		return err
	}
	return syscall.Exec(p, args, os.Environ())
}

// join copies c to a connection to addr and back until either side closes.
func join(c net.Conn, addr string) {
	defer c.Close()
	d, err := net.Dial("tcp", addr)
	if err != nil {
		return
	}
	defer d.Close()
	go func() {
		io.Copy(d, c)
		d.Close()
	}()
	io.Copy(c, d)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "exitnet:", err)
	os.Exit(2)
}
