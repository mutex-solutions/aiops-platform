// SPDX-License-Identifier: Apache-2.0

package run

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	nethttp "net/http"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	load "github.com/mutex-solutions/aiops-platform/test/dist/def/load/v0"
	"github.com/mutex-solutions/aiops-platform/test/internal/restartgate"
)

// suite is one run.
type suite struct {
	d       *Driver
	cmd     Command
	id      string // of the run, before the ids of its operations
	address string // of the public listener
	client  *nethttp.Client
	ports   restartgate.Ports

	ledger   *restartgate.Ledger
	gate     *restartgate.Gate
	ops      sync.WaitGroup
	quiet    atomic.Bool // no operation runs, so nothing is polled either
	polling  sync.Mutex  // held for one read of the results
	stop     context.CancelFunc
	poller   sync.WaitGroup
	baseline restartgate.Resources
	leaked   []net.Conn                // of the fault LeakConn
	dead     atomic.Pointer[time.Time] // of the fault StopLater

	mu      sync.Mutex
	failed  error // the last one of an attempt
	costs   []time.Duration
	answers []answer // nil while no restart is looked at
	saying  bool
	seen    map[int]int // by the process id of a session, the generation of its provider when it was first read
}

// answer is one 401 of the route: its owner took calls then.
type answer struct{ sent, came time.Time }

func (d *Driver) suite(ctx context.Context, cmd Command) (*suite, error) {
	if _, ok := d.Load.Locate(cmd.Provider); !ok {
		return nil, fmt.Errorf("no row %q", cmd.Provider)
	}
	e, _ := d.Load.Locate(restartgate.HTTPServer)
	config, _ := e.Spec.Config.(map[string]any)
	listen, _ := config["listen"].(map[string]any)
	s := &suite{d: d, cmd: cmd, id: fmt.Sprintf("%d-%d", cmd.Seq, time.Now().UnixNano()), gate: restartgate.NewGate(restartgate.MaxConcurrent),
		ports:  restartgate.Ports{Listen: map[int]string{}, Peer: map[int]string{}},
		client: &nethttp.Client{Transport: &nethttp.Transport{MaxIdleConnsPerHost: 2 * restartgate.MaxConcurrent}}}
	for name, v := range listen {
		address, _ := v.(string)
		_, port, err := net.SplitHostPort(address)
		n, perr := strconv.Atoi(port)
		if err != nil || perr != nil || n == 0 {
			return nil, fmt.Errorf("the %s listener of %s has the address %q, and the load needs one with a port", name, restartgate.HTTPServer, address)
		}
		s.ports.Listen[n] = name
		if name == "public" {
			s.address = address
		}
	}
	if s.address == "" {
		return nil, fmt.Errorf("no row %s with a public listener", restartgate.HTTPServer)
	}
	for port, name := range cmd.Peers {
		s.ports.Peer[port] = name
	}
	s.ledger = restartgate.NewLedger(load.Job, load.Event)
	if s.routed() {
		s.ledger = restartgate.NewLedger()
	}
	polls, stop := context.WithCancel(ctx)
	s.stop = stop
	s.poller.Go(func() { s.results(ctx, polls) })
	return s, nil
}

func (s *suite) close() {
	s.ops.Wait()
	s.stop()
	s.poller.Wait()
	s.client.CloseIdleConnections()
	for _, c := range s.leaked {
		_ = c.Close()
	}
}

// routed says that an operation of this run is the request alone: of http-server the answer
// is what decision 40 asks for, and the rest of the load goes on beside it.
func (s *suite) routed() bool { return s.cmd.Provider == restartgate.HTTPServer }

func (s *suite) last() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed == nil {
		return errors.New("none")
	}
	return s.failed
}

// load fires n operations on the schedule from start.
func (s *suite) load(ctx context.Context, start time.Time, n int, name string) {
	fire, stop := context.WithCancel(ctx)
	defer stop()
	restartgate.OpenLoop(fire, start, s.cmd.Interval(), func(i int, scheduled, started time.Time) {
		if i == n-1 {
			stop()
		}
		id := fmt.Sprintf("%s-%s-%08d", s.id, name, i)
		s.ledger.Start(id, scheduled, started)
		drop := s.cmd.Fault == DropAck && name == "op" && i%s.cmd.Arrivals() == 0
		s.ops.Go(func() { s.operate(ctx, id, scheduled, drop) })
		if i%50 == 0 {
			begun := time.Now()
			if leave, ok := s.d.C.Enter(); ok {
				leave()
				took := time.Since(begun)
				s.mu.Lock()
				s.costs = append(s.costs, took)
				s.mu.Unlock()
			}
		}
	})
}

// cost sums up the samples since the last call.
func (s *suite) cost() *Cost {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.costs
	s.costs = nil
	return &Cost{Samples: len(d), P50: restartgate.Quantile(d, 0.5), P99: restartgate.Quantile(d, 0.99), Max: restartgate.Quantile(d, 1)}
}

// operate runs one operation to its acknowledgement, or gives it up at its timeout. Each
// attempt has the same id and does what the ones before it did not.
func (s *suite) operate(ctx context.Context, id string, scheduled time.Time, drop bool) {
	ctx, cancel := context.WithDeadline(ctx, scheduled.Add(s.cmd.OpTimeout))
	defer cancel()
	parts := []func(context.Context, string) error{s.do, s.request}
	if s.routed() {
		parts = parts[1:]
	}
	for !drop && len(parts) > 0 {
		if s.gate.Acquire(ctx) != nil {
			s.ledger.TimeOut(id)
			return
		}
		s.ledger.Attempt(id)
		var err error
		for err == nil && len(parts) > 0 {
			if err = parts[0](ctx, id); err == nil {
				parts = parts[1:]
			}
		}
		s.gate.Release()
		if err == nil {
			break
		}
		class := restartgate.Classify(err)
		if errors.Is(err, errAway) {
			class = "away"
		}
		if errors.Is(err, errUnserved) {
			class = "503"
		}
		s.ledger.Fail(id, class)
		s.mu.Lock()
		s.failed = err
		s.mu.Unlock()
		if sleep(ctx, time.Now().Add(restartgate.Backoff)) != nil {
			s.ledger.TimeOut(id)
			return
		}
	}
	s.ledger.Ack(id, time.Now())
	if s.routed() {
		_ = s.do(ctx, id) // the load beside the requests, which no bound reads here
	}
}

func (s *suite) do(ctx context.Context, id string) error {
	if dead := s.dead.Load(); dead != nil && time.Now().After(*dead) {
		return errors.New("the fault " + StopLater)
	}
	w, err := s.d.current()
	if err != nil {
		return err
	}
	return w.Do(ctx, id)
}

// errUnserved is the 503 of a route whose owner is there.
var errUnserved = errors.New("the route answers 503 while its owner is ACTIVE")

// request asks for the route of the load row. The 401 of the guard, the 503 for an owner that
// is not ACTIVE and what the handler answers once a request has an identity complete it; an
// answer that the route is not known does not, and neither does a 503 while the load row is
// there. The row leaves a moment after the server says so, and that request is tried again.
func (s *suite) request(ctx context.Context, id string) error {
	req, err := nethttp.NewRequestWithContext(ctx, nethttp.MethodPost, "http://"+s.address+load.Path, strings.NewReader(id))
	if err != nil {
		return err
	}
	sent := time.Now()
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	_, err = io.Copy(io.Discard, resp.Body)
	if err = errors.Join(err, resp.Body.Close()); err != nil {
		return err
	}
	switch resp.StatusCode {
	case nethttp.StatusUnauthorized:
		s.mu.Lock()
		if s.saying {
			s.answers = append(s.answers, answer{sent, time.Now()})
		}
		s.mu.Unlock()
	case nethttp.StatusServiceUnavailable:
		if _, err := s.d.current(); err == nil {
			return errUnserved
		}
	case nethttp.StatusNoContent:
	default:
		return fmt.Errorf("the route answers %s", resp.Status)
	}
	return nil
}

func (s *suite) sayAnswers(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saying, s.answers = on, nil
}

// strayAnswers counts the requests that were answered as if the owner of the route were
// there, between the moment when it was unloaded and the one when it began to come back. The
// event of the second reaches the driver a little late, so the last moments are left out.
func (s *suite) strayAnswers(unloaded, loading time.Time) (n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.answers {
		if a.sent.After(unloaded) && a.came.Before(loading.Add(-20*time.Millisecond)) {
			n++
		}
	}
	return n
}

// slow is a call of the route whose body is not whole yet, so the server holds it open: it
// reads the rest of the body before it answers, on a connection that is to stay.
type slow struct {
	conn net.Conn
	came chan struct{} // closed with the answer, or the end of the connection
	once sync.Once
}

func (s *suite) slowCall(ctx context.Context) (*slow, error) {
	c := &slow{came: make(chan struct{})}
	conn, err := new(net.Dialer).DialContext(ctx, "tcp", s.address)
	if err == nil {
		_, err = fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: %s\r\nContent-Length: 2\r\n\r\n1", load.Path, s.address)
	}
	if err != nil {
		close(c.came)
		return c, err
	}
	c.conn = conn
	go func() {
		defer close(c.came)
		_, _ = conn.Read(make([]byte, 1))
	}()
	return c, nil
}

func (c *slow) open() bool {
	select {
	case <-c.came:
		return false
	default:
		return true
	}
}

// end sends the rest of the body at at and waits for the answer.
func (c *slow) end(at time.Time) {
	time.Sleep(time.Until(at))
	c.once.Do(func() {
		if c.conn != nil {
			_ = c.conn.SetDeadline(time.Now().Add(5 * time.Second))
			_, _ = c.conn.Write([]byte("2"))
			<-c.came
			_ = c.conn.Close()
		}
	})
}

// results reads the results that come back into the ledger until polls ends, which cuts no
// read short: that would close its connection. The load row is away during a restart; what
// is written meanwhile is read once it is back.
func (s *suite) results(ctx, polls context.Context) {
	var cursor int64
	poll(polls, 50*time.Millisecond, time.Now().Add(24*time.Hour), func() bool {
		if s.quiet.Load() {
			return false
		}
		s.polling.Lock()
		defer s.polling.Unlock()
		w, err := s.d.current()
		if err != nil {
			return false
		}
		got, next, err := w.Done(ctx, cursor)
		if err != nil {
			return false
		}
		cursor = next
		at := time.Now()
		for _, r := range got {
			s.ledger.Result(r.ID, r.Via, at)
		}
		return false
	})
}

// settled reads what the process owns with no load. A library has goroutines that come and go
// at rest, as those of the fetch of a queue of jobs, so one reading tells nothing: with a
// baseline it is one that agrees with it, or the last one, and with none the one that came
// most often, with what the others had more or less of.
func (s *suite) settled(ctx context.Context, baseline *restartgate.Resources) (now restartgate.Resources, err error) {
	wait := 10 * time.Second
	if baseline != nil {
		wait = cmp.Or(s.cmd.Settle, 2*time.Minute)
	}
	s.quiet.Store(true)
	s.polling.Lock()
	defer s.polling.Unlock()
	open := map[string]time.Time{} // the transactions, by the first time that they were seen
	seen, most, all := map[string]int{}, 0, []restartgate.Resources(nil)
	often, begun := restartgate.Resources{}, time.Now()
	poll(ctx, 50*time.Millisecond, time.Now().Add(wait), func() bool {
		time.Sleep(rand.N(200 * time.Millisecond)) // no even pace, which those may have too
		s.client.CloseIdleConnections()
		if now, err = s.resources(ctx, true); err != nil {
			return false
		}
		tx := s.transactions(ctx)
		stuck := 0
		for id := range tx {
			if open[id].IsZero() {
				open[id] = time.Now()
			}
			if time.Since(open[id]) > 2*time.Second {
				stuck++
			}
		}
		if stuck > 0 {
			now.Sessions = append(now.Sessions, restartgate.Count{Owner: "database", Name: restartgate.StuckSession, Count: stuck})
		}
		if len(tx) > 0 { // one that has not ended yet
			return false
		}
		if baseline != nil {
			return len(restartgate.Leaks(*baseline, now)) == 0
		}
		all = append(all, now)
		alike := now
		alike.Heap = 0
		key := fmt.Sprint(alike)
		if seen[key]++; seen[key] >= most {
			most, often = seen[key], now
		}
		return most >= 5 && time.Since(begun) > 2*time.Second
	})
	if baseline == nil && most > 0 {
		now = often
		now.Varied = restartgate.Varied(all)
	}
	if err == nil {
		err = ctx.Err()
	}
	return now, err
}

// resources reads what the process owns now.
func (s *suite) resources(ctx context.Context, quiet bool) (restartgate.Resources, error) {
	w, err := s.d.current()
	if err != nil {
		return restartgate.Resources{}, err
	}
	sessions, seen, port, err := s.sessions(ctx, w)
	if err != nil {
		return restartgate.Resources{}, err
	}
	if port != 0 {
		s.ports.Peer[port] = "postgres"
	}
	r, err := restartgate.Process(s.ports)
	if err != nil {
		return restartgate.Resources{}, err
	}
	r.Quiet, r.Live = quiet, map[string]int{}
	// A connection at rest may keep a goroutine from a write that was slow, until its next
	// use. The sessions and the descriptors count the connections.
	r.Goroutines = slices.DeleteFunc(r.Goroutines, func(c restartgate.Count) bool { return strings.HasSuffix(c.Name, "bgreader.(*BGReader).bgRead") })
	for _, one := range sessions {
		name := ""
		if one.Transaction != "" {
			name = "in a transaction"
		}
		c := restartgate.Count{Owner: one.Role, Name: name}
		if one.Provider != "" {
			c.Generation, r.Live[one.Role] = seen[one.PID], s.d.generation(one.Provider)
		}
		r.Sessions = add(r.Sessions, c)
	}
	g, _ := s.d.Rows.Committed(composition.ScopeProcess)
	for _, row := range g.Rows {
		if row.Fiber == 0 {
			continue
		}
		r.Live[row.Plugin] = s.d.generation(row.Plugin)
		r.Entries = add(r.Entries, restartgate.Count{Owner: row.Plugin, Name: "fiber " + string(row.State)})
		for _, label := range row.Registrations {
			r.Entries = add(r.Entries, restartgate.Count{Owner: row.Plugin, Name: label})
		}
	}
	return r, nil
}

func add(counts []restartgate.Count, one restartgate.Count) []restartgate.Count {
	for i, c := range counts {
		if c.Owner == one.Owner && c.Generation == one.Generation && c.Name == one.Name {
			counts[i].Count++
			return counts
		}
	}
	one.Count = 1
	return append(counts, one)
}

// sessions reads the sessions of the site, and the generation of each one's provider at the
// reading that found it first. PostgreSQL gives the start of a session to no other role, so its
// process id tells it: each restart comes right after a reading, and what that one found is of
// the generation that ends.
// ponytail: an id that the server gives again between two readings passes for the old session.
func (s *suite) sessions(ctx context.Context, w load.Work) (all []load.Session, seen map[int]int, port int, err error) {
	if all, port, err = w.Sessions(ctx); err != nil {
		return nil, nil, 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	seen = map[int]int{} // without those that ended
	for _, one := range all {
		seen[one.PID] = cmp.Or(s.seen[one.PID], s.d.generation(one.Provider))
	}
	s.seen = seen
	return all, seen, port, nil
}

// transactions lists the transactions that are open on the database, nil when it cannot tell.
func (s *suite) transactions(ctx context.Context) map[string]bool {
	w, err := s.d.current()
	if err != nil {
		return nil
	}
	sessions, _, _, err := s.sessions(ctx, w)
	if err != nil {
		return nil
	}
	out := map[string]bool{}
	for _, one := range sessions {
		if one.Transaction != "" {
			out[fmt.Sprint(one.PID, " ", one.Transaction)] = true
		}
	}
	return out
}

func listeners(r restartgate.Resources) (n int) {
	for _, c := range r.FDs {
		if strings.HasPrefix(c.Name, "listen:") {
			n += c.Count
		}
	}
	return n
}

// goroutines returns the stack of each goroutine by its id, which the runtime gives to one
// alone: one that is there before and after a restart is the same.
func goroutines() map[string]string {
	var text bytes.Buffer
	if err := pprof.Lookup("goroutine").WriteTo(&text, 2); err != nil {
		return nil
	}
	out := map[string]string{}
	for stack := range strings.SplitSeq(text.String(), "\n\n") {
		if rest, ok := strings.CutPrefix(stack, "goroutine "); ok {
			id, _, _ := strings.Cut(rest, " ")
			out[id] = stack
		}
	}
	return out
}
