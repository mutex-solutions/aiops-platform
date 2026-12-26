// SPDX-License-Identifier: Apache-2.0

// Command shop is a small shop: a front, a service that takes orders, a worker that sends them, and what a
// shop has beside them, the report of the day, the archive of the database and its visitors. It tells its
// collector what it does by OTLP, and standard output too.
//
//	shop front|orders|worker|visitors|archive|report [flags]
//	shop switch [<name> on|off]     the switches of the shop that runs here, or one of them
//	shop note <text>                has the shop that runs here write a line
//
// What it needs of its site is in the environment: DATABASE_URL, with the password in PGPASSWORD,
// ORDERS_URL, FRONT_URL and the variables OTEL_* of any program.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// exit is an error that ends the program with a status of its own.
type exit struct {
	code int
	error
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Getenv, os.Stdout)
	stop()
	if err == nil {
		return
	}
	fmt.Fprintln(os.Stderr, "shop:", err)
	var e exit
	if errors.As(err, &e) {
		os.Exit(e.code)
	}
	os.Exit(1)
}

// shop is one process of the shop.
type shop struct {
	*signals
	env func(string) string

	mu       sync.Mutex
	ready    bool
	switches map[string]func(context.Context, bool) error
	on       map[string]bool
}

// roles are what a process can be. Each runs until ctx ends, but the report.
var roles = map[string]func(*shop, context.Context, *flag.FlagSet, []string) error{
	"front": (*shop).front, "orders": (*shop).orders, "worker": (*shop).worker, "visitors": (*shop).visitors, "archive": (*shop).archive, "report": (*shop).report,
}

func run(ctx context.Context, args []string, env func(string) string, out io.Writer) error {
	if len(args) == 0 {
		return exit{2, fmt.Errorf("usage: shop %s|switch|note", strings.Join(slices.Sorted(maps.Keys(roles)), "|"))}
	}
	switch args[0] {
	case "switch", "note":
		return ask(ctx, args, control(env), out)
	}
	role, ok := roles[args[0]]
	if !ok {
		return exit{2, fmt.Errorf("the shop has no %q", args[0])}
	}
	s := &shop{signals: newSignals(args[0], env, out), env: env, switches: map[string]func(context.Context, bool) error{}, on: map[string]bool{}}
	flags := flag.NewFlagSet("shop "+args[0], flag.ContinueOnError)
	flags.SetOutput(out)
	telling, told := context.WithCancel(context.WithoutCancel(ctx))
	var wg sync.WaitGroup
	wg.Go(func() { s.tell(telling) })
	err := role(s, ctx, flags, args[1:])
	var e exit
	switch {
	case ctx.Err() != nil:
		err = nil // it was asked to end
	case errors.As(err, &e) && e.code == closed:
		s.log(levelInfo, e.Error())
	case err != nil:
		s.log(levelError, "the "+args[0]+" ends: "+err.Error())
	}
	told() // which sends what is left
	wg.Wait()
	return err
}

// parse reads the flags of a role.
func parse(flags *flag.FlagSet, args []string) error {
	if err := flags.Parse(args); err != nil {
		return exit{2, err}
	}
	if flags.NArg() > 0 {
		return exit{2, fmt.Errorf("unknown argument %q", flags.Arg(0))}
	}
	return nil
}

// can gives the shop a switch.
func (s *shop) can(name string, turn func(context.Context, bool) error) { s.switches[name] = turn }

func (s *shop) is(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.on[name]
}

func (s *shop) setReady(ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ready = ok
}

func (s *shop) isReady() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ready
}

// control is the address on which a shop hears its switches, in its own pod alone.
func control(env func(string) string) string {
	if at := env("SHOP_CONTROL"); at != "" {
		return at
	}
	return "127.0.0.1:9090"
}

// serve answers on the address, on that of the switches and on the two paths of the probes, until ctx ends.
func (s *shop) serve(ctx context.Context, at string, mux *http.ServeMux) error {
	mux.HandleFunc("GET /livez", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !s.isReady() {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, "ok")
	})
	own := http.NewServeMux()
	own.HandleFunc("GET /switch", func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, name := range slices.Sorted(maps.Keys(s.switches)) {
			fmt.Fprintf(w, "%s %s\n", name, map[bool]string{true: "on", false: "off"}[s.on[name]])
		}
	})
	own.HandleFunc("POST /switch", func(w http.ResponseWriter, r *http.Request) {
		name, on := r.FormValue("name"), r.FormValue("on") == "true"
		turn, ok := s.switches[name]
		if !ok {
			http.Error(w, "there is no switch "+name, http.StatusNotFound)
			return
		}
		if err := turn(r.Context(), on); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.mu.Lock()
		s.on[name] = on
		s.mu.Unlock()
	})
	own.HandleFunc("POST /note", func(_ http.ResponseWriter, r *http.Request) { s.log(levelInfo, r.FormValue("text")) })
	servers := []*http.Server{{Addr: at, Handler: mux, ReadHeaderTimeout: 10 * time.Second}, {Addr: control(s.env), Handler: own, ReadHeaderTimeout: 10 * time.Second}}
	ended := make(chan error, len(servers))
	for _, srv := range servers {
		l, err := net.Listen("tcp", srv.Addr)
		if err != nil {
			return err
		}
		defer srv.Close()
		go func() { ended <- srv.Serve(l) }()
	}
	select {
	case err := <-ended:
		return err
	case <-ctx.Done():
	}
	last, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return servers[0].Shutdown(last)
}

// ask is the client of the switches.
func ask(ctx context.Context, args []string, at string, out io.Writer) error {
	form, path := url.Values{}, "/"+args[0]
	switch {
	case args[0] == "note" && len(args) == 2:
		form.Set("text", args[1])
	case args[0] == "switch" && len(args) == 1:
	case args[0] == "switch" && len(args) == 3 && (args[2] == "on" || args[2] == "off"):
		form.Set("name", args[1])
		form.Set("on", fmt.Sprint(args[2] == "on"))
	default:
		return exit{2, errors.New("usage: shop switch [<name> on|off] | shop note <text>")}
	}
	method := http.MethodPost
	if len(args) == 1 {
		method = http.MethodGet
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, method, "http://"+at+path, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err == nil && res.StatusCode != http.StatusOK {
		return errors.New(strings.TrimSpace(string(b)))
	}
	_, bad := out.Write(b)
	return errors.Join(err, bad)
}

// every calls f at once and then after each pause, until ctx ends.
func every(ctx context.Context, pause time.Duration, f func()) {
	for t := time.NewTicker(pause); ; {
		f()
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}
