// SPDX-License-Identifier: Apache-2.0

// Package egress is aiops egress, the network allow-list of a remote plugin (ADR-047,
// addition of 2026-12-23): a proxy that admits CONNECT to the listed <host>:<port> and
// nothing else. A name is matched before it is looked up, so the proxy asks no resolver
// for a name that the list lacks, and the address is checked once the name is resolved,
// on the dial itself, so no second answer of the resolver passes. It runs beside the
// instance in a container of the aiops image and holds the only route out.
package egress

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"syscall"
	"time"

	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
)

const (
	dialWait   = 10 * time.Second // the lookup and the dial of one CONNECT
	headerWait = 10 * time.Second // the head of one request
	// tunnels bounds the open tunnels, so that an instance cannot take the memory of the
	// host through its proxy.
	// ponytail: one bound for every plugin, a flag when a plugin needs more at once.
	tunnels = 512
	usage   = "usage: aiops egress [--listen <address>:<port>] [--allow <host>:<port>]... [--refuse <cidr>]...\n"
)

type proxy struct {
	allow  map[string]bool // <host>:<port> as target writes it
	refuse []netip.Prefix
	open   chan struct{} // one item for each open tunnel
	log    *log.Logger
}

// Run serves aiops egress with the arguments after the subcommand until ctx ends, and
// returns the exit code: 0, 2 for a bad command line and 1 where it cannot listen.
func Run(ctx context.Context, args []string, stderr io.Writer) int {
	p := &proxy{allow: map[string]bool{}, open: make(chan struct{}, tunnels), log: log.New(stderr, "aiops egress: ", log.LstdFlags|log.LUTC)}
	fl := flag.NewFlagSet("aiops egress", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	listen := fl.String("listen", "0.0.0.0:3128", "")
	fl.Func("allow", "", func(v string) error {
		host, port, err := net.SplitHostPort(v)
		n, perr := strconv.ParseUint(port, 10, 16)
		if err != nil || perr != nil || n == 0 || host == "" {
			return errors.New("not <host>:<port>")
		}
		p.allow[target(host, strconv.FormatUint(n, 10))] = true
		return nil
	})
	fl.Func("refuse", "", func(v string) error {
		r, err := netip.ParsePrefix(v)
		if err == nil && r.Addr().Is4In6() {
			err = errors.New("write the IPv4 range itself") // it would match nothing
		}
		p.refuse = append(p.refuse, r)
		return err
	})
	err := fl.Parse(args)
	if err == nil && fl.NArg() > 0 {
		err = fmt.Errorf("unknown argument %q", fl.Arg(0))
	}
	if err == nil {
		_, _, err = net.SplitHostPort(*listen)
	}
	if err != nil {
		fmt.Fprintf(stderr, "aiops egress: %v\n"+usage, err)
		return 2
	}
	l, err := net.Listen("tcp", *listen)
	if err != nil {
		p.log.Print(err)
		return 1
	}
	s := &http.Server{Handler: p, ReadHeaderTimeout: headerWait, IdleTimeout: headerWait, MaxHeaderBytes: 16 << 10, ErrorLog: p.log}
	defer context.AfterFunc(ctx, func() { _ = s.Close() })()
	if err := s.Serve(l); ctx.Err() == nil {
		p.log.Print(err)
		return 1
	}
	return 0
}

// target is host and port as the list holds them and as the proxy dials them: a name in
// lower case without the dot of the root, and an address in its one form.
func target(host, port string) string {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if a, err := netip.ParseAddr(host); err == nil {
		host = a.Unmap().String()
	}
	return net.JoinHostPort(host, port)
}

func (p *proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect {
		p.log.Printf("refused %s: CONNECT alone is served", r.Method)
		w.Header().Set("Allow", http.MethodConnect)
		http.Error(w, "aiops egress serves CONNECT alone", http.StatusMethodNotAllowed)
		return
	}
	// The authority of the request line, never the Host header.
	host, port, err := net.SplitHostPort(r.URL.Host)
	to := target(host, port)
	if err != nil || !p.allow[to] {
		p.log.Printf("refused %q: the manifest of the plugin does not list it", r.URL.Host)
		http.Error(w, "the network allow-list of the plugin does not hold "+strconv.Quote(r.URL.Host), http.StatusForbidden)
		return
	}
	select {
	case p.open <- struct{}{}:
		defer func() { <-p.open }()
	default:
		p.log.Printf("refused %q: %d tunnels are open", r.URL.Host, tunnels)
		http.Error(w, "too many open connections of the plugin", http.StatusServiceUnavailable)
		return
	}
	d := net.Dialer{Timeout: dialWait, Control: func(_, address string, _ syscall.RawConn) error {
		a, err := netip.ParseAddrPort(address)
		if err == nil {
			err = dialer.Check(a.Addr(), p.refuse) // what dialer-guarded refuses
		}
		return err
	}}
	up, err := d.DialContext(r.Context(), "tcp", to)
	if err != nil {
		code := http.StatusBadGateway
		if errors.Is(err, dialer.ErrRefused) {
			code = http.StatusForbidden
		}
		p.log.Printf("refused %q: %v", r.URL.Host, err)
		http.Error(w, "aiops egress did not reach "+strconv.Quote(r.URL.Host), code)
		return
	}
	defer up.Close()
	down, buf, err := http.NewResponseController(w).Hijack()
	if err != nil {
		p.log.Print(err)
		return
	}
	defer down.Close()
	if _, err := io.WriteString(down, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	done := make(chan struct{})
	go func() { // buf holds what the client sent after the request
		defer close(done)
		carry(up, buf)
	}()
	carry(down, up)
	<-done
}

// carry copies src to dst and hands on the end: the half-close where src ended, and the
// end of dst where the copy failed, which ends the other direction too.
func carry(dst net.Conn, src io.Reader) {
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return
	}
	if c, ok := dst.(interface{ CloseWrite() error }); ok {
		_ = c.CloseWrite()
	}
}
