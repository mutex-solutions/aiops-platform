// SPDX-License-Identifier: Apache-2.0

package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// siteTenant is the tenant of a site with one. Tenant create refuses its id (00-decisions.md
// section 5.1).
const siteTenant = "default"

// row is one activation of the row.
type row struct {
	Config
	act     *kernel.Context
	log     *slog.Logger
	http    *http.Client
	conns   *conns
	id      string // of the row
	tools   tools.Registry
	secrets secrets.Secrets
	dir     tenants.Tenants
	mint    tenants.Mint

	maxAge time.Duration                     // MaxAge
	by     atomic.Pointer[string]            // the tenant whose session speaks for the row, nil until the tools are registered
	known  atomic.Pointer[map[string]string] // the digest of each tool of the list that matched last
	wake   chan struct{}                     // the server says that its list changed

	begins chan beginning // the streams that wait for their server

	mu    sync.Mutex
	slots map[string]*slot // by tenant
	calls map[*call]bool   // those under way
	ended []*session       // those to close
	over  chan struct{}    // ended has one
	until atomic.Int64     // when the row stops to say goodbye to its server, in Unix nanoseconds; 0 while it runs
}

// slot is the session of one tenant, or its place. turn is held while one is opened.
type slot struct {
	h    tenants.Handle
	turn chan struct{}
	live atomic.Pointer[session]
	odd  string // with turn: the digest of the other list that the server gave this tenant last
}

// session is one session with the server, whose tool list was the recorded one.
type session struct {
	*mcp.ClientSession
	since time.Time
	stale atomic.Bool // it is not used again: its server or its connection said that the list may differ
	known atomic.Bool // its list was compared

	mu   sync.Mutex
	sent []string // each credential that its requests carried, in every form of it
}

// carries keeps the credential of the header Authorization, so that no text of the server is passed on
// with it.
func (l *session) carries(auth string) {
	scheme, sent, _ := strings.Cut(auth, " ")
	texts := []string{sent}
	if pair, err := base64.StdEncoding.DecodeString(sent); scheme == "Basic" && err == nil {
		_, password, _ := strings.Cut(string(pair), ":")
		texts = append(texts, string(pair), password)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, t := range texts {
		if !slices.Contains(l.sent, t) {
			l.sent = append(l.sent, t)
		}
	}
}

// hide takes the credentials of the session out of text. An answer that is data keeps a word that a
// short one is too: it would be cut to pieces, and show by the gaps what was sent.
func (l *session) hide(text string, data bool) string {
	l.mu.Lock()
	sent := slices.Clone(l.sent)
	l.mu.Unlock()
	return secrets.Hide(text, slices.DeleteFunc(sent, func(s string) bool { return data && len(s) < 8 })...)
}

// quiet returns err with no credential in its text, nor in that of the server. It writes into nothing: some errors
// of the library are one value for every session of the process.
func (l *session) quiet(err error) error {
	out := quietError{error: err, text: l.hide(err.Error(), false)}
	if said := (*jsonrpc.Error)(nil); errors.As(err, &said) {
		clean := *said
		clean.Message = l.hide(said.Message, false)
		out.said = &clean
	}
	return out
}

type quietError struct {
	error
	text string
	said *jsonrpc.Error // what the server said, nil for none
}

func (e quietError) Error() string { return e.text }
func (e quietError) Unwrap() error { return e.error }

// As gives what the server said with no credential in it.
func (e quietError) As(target any) bool {
	p, ok := target.(**jsonrpc.Error)
	if ok = ok && e.said != nil; ok {
		*p = e.said
	}
	return ok
}

// unfitError is an error that no later try mends: the row is FAILED by it.
type unfitError struct{ error }

func (e unfitError) Unwrap() error { return e.error }

func unfit(err error) bool { return errors.As(err, new(unfitError)) }

// listError is that of a session whose tool list is another one than the recorded one.
type listError struct{ digest, how string }

func (e listError) Error() string {
	return fmt.Sprintf("the tool list of the MCP server is not the recorded one: its digest is %s, and %s", e.digest, e.how)
}

// watch keeps the comparison up to date for the life of the row. Its error fails the row, which
// takes the tools back.
func (r *row) watch(ctx context.Context, last error) error {
	pause := minWait
	for {
		wait := r.maxAge
		if last != nil {
			wait, pause = pause, min(2*pause, maxWait)
		} else {
			pause = minWait
		}
		select {
		case <-ctx.Done():
			return nil
		case <-r.wake:
		case <-time.After(wait):
		}
		within, cancel := context.WithTimeout(ctx, r.Timeout)
		err := r.look(within)
		cancel()
		switch {
		case ctx.Err() != nil:
			return nil
		case unfit(err):
			return err
		case err != nil && last == nil:
			r.log.WarnContext(ctx, "the MCP server is not reached", "error", err)
		case err == nil && last != nil:
			r.log.InfoContext(ctx, "the MCP server is reached, and its tool list is the recorded one")
		}
		last = err
		select { // a server that says all the time that its list changed is not asked all the time
		case <-ctx.Done():
			return nil
		case <-time.After(minWait):
		}
	}
}

// look closes the sessions that are old and has one tenant at least with a session whose list is the
// recorded one: the tenant that speaks for the row, or the next one, which then speaks for it. With the
// first one it registers the tools. A server may list tools by what a token allows, so another list says
// nothing of the row while there may be a tenant that gets the recorded one: the row is unfit when each
// tenant with a credential was reached and none does. Once one list differs, a session that is not old
// yet is compared again as well, so that a list that really changed is seen in the same look.
//
// ponytail: it asks the tenants one after the other until one has a session, all within one bound.
// Start behind the last one that answered when a site has many tenants with a dead credential.
func (r *row) look(ctx context.Context) error {
	r.mu.Lock()
	for _, s := range r.slots {
		if l := s.live.Load(); l != nil && time.Since(l.since) >= r.maxAge && s.live.CompareAndSwap(l, nil) {
			r.end(l)
		}
	}
	r.mu.Unlock()
	ids, err := []string{siteTenant}, error(nil)
	if r.Auth.Secret != "" {
		if ids, err = r.dir.List(ctx); err != nil {
			return err
		}
	}
	if by := r.by.Load(); by != nil {
		ids = slices.Insert(slices.DeleteFunc(ids, func(id string) bool { return id == *by }), 0, *by)
	}
	last, away := errors.New("no tenant has a credential for it"), false
	var other listError
	for _, id := range ids {
		h, err := r.mint.Mint(id)
		if err != nil {
			return err
		}
		on, err := r.dir.Switch(tenants.With(ctx, h), r.id)
		if err != nil && !errors.Is(err, tenants.ErrNotFound) { // its credential goes nowhere on a guess
			last, away = fmt.Errorf("whether the row is enabled for the tenant %s: %w", id, err), true
			continue
		}
		if !on {
			continue
		}
		switch _, err = r.session(ctx, h); {
		case err == nil:
			r.by.Store(&id)
			return nil
		case unfit(err):
			return err
		case errors.As(err, &other):
			r.doubt()
		case !errors.Is(err, tools.ErrPrerequisite):
			last, away = fmt.Errorf("as the tenant %s: %w", id, err), true
		}
	}
	switch {
	case other.digest == "":
		return last
	case away: // nobody knows what that tenant would get
		return errors.Join(other, last)
	}
	return unfitError{other}
}

// nudge has watch look now.
func (r *row) nudge() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// doubt has every tenant compared again before its next call, since the server gave another list to
// one: that of the others may have changed as well.
func (r *row) doubt() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.slots {
		if l := s.live.Load(); l != nil {
			l.stale.Store(true)
		}
	}
}

// drop has l closed and out of its slot, where it is still there.
func (r *row) drop(s *slot, l *session) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s.live.CompareAndSwap(l, nil) {
		r.end(l)
	}
}

// session returns the session of the tenant of h, a new one where there is none that may be used. A
// new one is compared before anybody gets it.
func (r *row) session(ctx context.Context, h tenants.Handle) (*session, error) {
	r.mu.Lock()
	s := r.slots[h.Tenant()]
	if s == nil {
		s = &slot{h: h, turn: make(chan struct{}, 1)}
		r.slots[h.Tenant()] = s
	}
	r.mu.Unlock()
	select {
	case s.turn <- struct{}{}:
		defer func() { <-s.turn }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if l := s.live.Load(); l != nil {
		if !l.stale.Load() && time.Since(l.since) < r.maxAge {
			return l, nil
		}
		r.drop(s, l)
	}
	l, err := r.connect(ctx, h)
	var other listError
	if errors.As(err, &other) && s.odd != other.digest {
		s.odd = other.digest
		if r.by.Load() != nil {
			r.doubt()
			r.nudge()
		}
	}
	if err != nil {
		return nil, err
	}
	s.odd = ""
	s.live.Store(l)
	return l, nil
}

// end has l closed once its calls are over. r.mu is held.
func (r *row) end(l *session) {
	r.ended = append(r.ended, l)
	select {
	case r.over <- struct{}{}:
	default:
	}
}

// take returns the sessions that end was called for.
func (r *row) take() (all []*session) {
	r.mu.Lock()
	defer r.mu.Unlock()
	all, r.ended = r.ended, nil
	return all
}

// closeEnded closes them for as long as the row runs. Each may wait for its last call.
func (r *row) closeEnded(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-r.over:
		}
		for _, l := range r.take() {
			_ = l.Close()
		}
	}
}

// goodbye is how long a server may take to hear that a session is over, and goodbyes the bound for
// all of them when the row ends.
const goodbye, goodbyes = time.Second, 3 * time.Second

// close ends every session. It runs when no call is left.
func (r *row) close(context.Context) error {
	r.until.Store(time.Now().Add(goodbyes).UnixNano())
	r.mu.Lock()
	for _, s := range r.slots {
		if l := s.live.Swap(nil); l != nil {
			r.end(l)
		}
	}
	r.mu.Unlock()
	for _, l := range r.take() {
		_ = l.Close()
	}
	r.http.CloseIdleConnections() // which ends the dials that nobody waits for too
	r.conns.close()
	return nil
}

// conns are the connections of the row. net/http closes the one of a request that was given up on a
// goroutine of its own, which no release of the row waits for, so the row closes what is left itself.
type conns struct {
	dialer.Dialer
	dials sync.WaitGroup // under way
	mu    sync.Mutex
	open  map[*conn]bool // nil once the row is released
}

type conn struct {
	net.Conn
	of *conns
}

func (c *conns) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	c.mu.Lock()
	over := c.open == nil
	if !over {
		c.dials.Add(1)
		defer c.dials.Done()
	}
	c.mu.Unlock()
	if over {
		return nil, kernel.ErrInactive
	}
	to, err := c.Dialer.DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	is := &conn{to, c}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.open == nil {
		return nil, errors.Join(kernel.ErrInactive, to.Close())
	}
	c.open[is] = true
	return is, nil
}

func (c *conn) Close() error {
	err := c.Conn.Close()
	c.of.mu.Lock()
	defer c.of.mu.Unlock()
	delete(c.of.open, c) // behind the close, so that one which is not there is closed
	return err
}

func (c *conns) close() {
	c.mu.Lock()
	left := c.open
	c.open = nil
	c.mu.Unlock()
	c.dials.Wait()
	for x := range left {
		_ = x.Conn.Close()
	}
}

// call is one call under way.
type call struct{ cancel context.CancelCauseFunc }

// hold has the call end with the row, whatever the server does, until release is called.
func (r *row) hold(cancel context.CancelCauseFunc) (release func()) {
	c := &call{cancel}
	r.mu.Lock()
	r.calls[c] = true
	r.mu.Unlock()
	if r.act.Std().Err() != nil {
		cancel(kernel.ErrInactive)
	}
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.calls, c)
	}
}

// cancelCalls ends the calls under way when the row is released.
func (r *row) cancelCalls(ctx context.Context) error {
	<-ctx.Done()
	r.mu.Lock()
	defer r.mu.Unlock()
	for c := range r.calls {
		c.cancel(kernel.ErrInactive)
	}
	return nil
}

// maxList is the most tools that a server may list, so that one which never ends its list is not
// read for ever.
const maxList = 2000

// connect opens a session as the tenant of h, reads the tool list and compares it.
func (r *row) connect(ctx context.Context, h tenants.Handle) (*session, error) {
	if _, err := r.credential(tenants.With(ctx, h)); err != nil {
		return nil, err
	}
	l := &session{since: time.Now()}
	changed := func(context.Context, *mcp.ToolListChangedRequest) {
		l.stale.Store(true)
		r.nudge()
	}
	// Neither sampling nor elicitation nor roots: the client has no handler and says so.
	client := mcp.NewClient(&mcp.Implementation{Name: "aiops-platform", Version: "v0"},
		&mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{}, MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true}, ToolListChangedHandler: changed})
	var list []*mcp.Tool // as the server sent it: ListTools leaves out a tool that its library does not take
	client.AddSendingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if l.known.Load() && method == "tools/list" {
				// The library asks again by itself where the server finds the headers of a call wrong,
				// and would then call by a list that nobody compared.
				l.stale.Store(true)
				return nil, errors.New("the tool list is read once for a session")
			}
			res, err := next(ctx, method, req)
			if page, ok := res.(*mcp.ListToolsResult); ok && err == nil {
				list = append(list, page.Tools...)
			}
			return res, err
		}
	})
	hc := *r.http
	hc.Transport = wire{r, h, l}
	// A redirect would carry the credential, and what a model wrote, to where no config points.
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: r.Endpoint, HTTPClient: &hc, MaxEventSize: int(r.MaxBytes)}, nil)
	if err != nil {
		return nil, l.quiet(fmt.Errorf("no session: %w", err))
	}
	l.ClientSession = cs
	for cursor, more := "", true; more && err == nil; {
		var page *mcp.ListToolsResult
		if page, err = cs.ListTools(ctx, &mcp.ListToolsParams{Cursor: cursor}); err == nil {
			cursor, more = page.NextCursor, page.NextCursor != ""
		}
		if len(list) > maxList {
			err = fmt.Errorf("it lists more than %d tools", maxList)
		}
	}
	if err != nil {
		err = l.quiet(fmt.Errorf("no tool list: %w", err))
	} else {
		l.known.Store(true)
		err = r.accept(ctx, h, list)
	}
	if err != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.end(l)
		return nil, err
	}
	return l, nil
}

// accept returns nil for the recorded list, and registers the tools with the first one. Another list is
// a listError, which look weighs.
func (r *row) accept(ctx context.Context, h tenants.Handle, list []*mcp.Tool) error {
	whole, each := Digests(list)
	if whole != r.ToolListDigest {
		known := r.ToolDigests
		if last := r.known.Load(); len(known) == 0 && last != nil {
			known = *last
		}
		r.log.ErrorContext(ctx, "the tool list of the MCP server is not the recorded one", "tenant", h.Tenant(), "toolListDigest", whole, "how", differ(known, each), "toolDigests", each)
		return listError{whole, differ(known, each)}
	}
	r.known.Store(&each)
	id := h.Tenant()
	if !r.by.CompareAndSwap(nil, &id) { // no call comes here before the tools are registered
		return nil
	}
	if err := r.offer(list); err != nil {
		return unfitError{err}
	}
	return nil
}

// credential returns the value of the header Authorization for the tenant of ctx, "" for a row that
// names no secret. The error of a tenant that has none matches tools.ErrPrerequisite, and none holds
// the secret.
func (r *row) credential(ctx context.Context) (string, error) {
	h, _ := tenants.FromContext(ctx)
	if r.Auth.Secret == "" {
		if h.Tenant() != siteTenant {
			return "", fmt.Errorf("%w: with no auth.secret the row serves the tenant %s alone", tools.ErrPrerequisite, siteTenant)
		}
		return "", nil
	}
	value, err := r.secrets.Get(ctx, r.Auth.Secret)
	switch value = bytes.TrimSpace(value); {
	case errors.Is(err, secrets.ErrNotFound):
		return "", fmt.Errorf("%w: the secret that auth.secret names", tools.ErrPrerequisite)
	case err != nil:
		return "", fmt.Errorf("the secret that auth.secret names: %w", err)
	case r.Auth.Scheme == "basic" && bytes.IndexByte(value, ':') > 0:
		return "Basic " + base64.StdEncoding.EncodeToString(value), nil
	case r.Auth.Scheme == "basic" || len(value) == 0 || bytes.ContainsFunc(value, func(c rune) bool { return c <= ' ' || c > '~' }):
		return "", fmt.Errorf("%w: the secret that auth.secret names is no credential of the scheme %s", tools.ErrPrerequisite, r.Auth.Scheme)
	}
	return "Bearer " + string(value), nil
}

// streamWait is how long a server may take to begin the stream of what it says by itself.
const streamWait = 2 * time.Second

// beginning is a stream that its server has not begun yet. cancel gives it up, and there is closed once
// the server answered.
type beginning struct {
	cancel context.CancelFunc
	there  chan struct{}
}

// begin returns the context of a stream, which ends where the server does not begin it in time. The
// caller calls begun with the answer, and stop when it is done with the stream.
func (r *row) begin(ctx context.Context) (_ context.Context, stop, begun func()) {
	ctx, cancel := context.WithCancel(ctx)
	b := beginning{cancel, make(chan struct{})}
	select {
	case r.begins <- b:
	case <-r.act.Std().Done():
		cancel()
	case <-ctx.Done():
	}
	return ctx, cancel, func() { close(b.there) }
}

// await gives up each stream that its server does not begin in time.
//
// ponytail: one at a time, so a server that begins none holds up the first session of each of many
// tenants in turn. Keep a list of deadlines when a site shows it.
func (r *row) await(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case b := <-r.begins:
			select {
			case <-b.there:
			case <-ctx.Done():
				b.cancel()
			case <-time.After(streamWait):
				b.cancel()
			}
		}
	}
}

// callKey is the key of the context.CancelCauseFunc of a call.
type callKey struct{}

// The causes that end a call.
var (
	errTooLarge = errors.New("the answer is larger than maxBytes")
	errSlow     = errors.New("no answer within timeout")
)

// wire sends the requests of one session: each as the tenant that the session is for, with a
// credential that is read for it, and with a bound on what is read of the answer.
type wire struct {
	r *row
	h tenants.Handle
	l *session
}

func (w wire) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, stop := tenants.With(req.Context(), w.h), func() {}
	auth, err := w.r.credential(ctx)
	if err == nil && req.Method == http.MethodDelete {
		wait := goodbye
		if until := w.r.until.Load(); until != 0 {
			wait = min(wait, time.Until(time.Unix(0, until)))
		}
		ctx, stop = context.WithTimeout(ctx, wait)
		err = ctx.Err()
	}
	if err != nil {
		stop()
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	stream := req.Method == http.MethodGet
	if stream {
		var begun func()
		ctx, stop, begun = w.r.begin(ctx)
		defer begun()
	}
	req = req.Clone(ctx)
	if auth != "" {
		w.l.carries(auth)
		req.Header.Set("Authorization", auth)
	}
	res, err := w.r.http.Transport.RoundTrip(req)
	if stream && (err != nil || res.StatusCode >= 500) {
		// The stream is optional, and the library would give up the session for it.
		if err == nil {
			_ = res.Body.Close()
		}
		stop()
		return &http.Response{StatusCode: http.StatusMethodNotAllowed, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{}, Body: http.NoBody, Request: req}, nil
	}
	if err != nil {
		stop()
		return nil, err
	}
	b := &body{ReadCloser: res.Body, left: w.r.MaxBytes, stop: stop, over: func() {}}
	if stream || req.Header.Get("Mcp-Method") == "subscriptions/listen" {
		// Each event has the bound, by MaxEventSize. Once the stream ends nobody hears of a change.
		b.left, b.end = -1, func() { w.l.stale.Store(true) }
	} else if cancel, ok := ctx.Value(callKey{}).(context.CancelCauseFunc); ok {
		b.over = func() { cancel(errTooLarge) }
	}
	res.Body = b
	return res, nil
}

// body is the body of an answer. left is what may still be read, or below 0 for a stream.
type body struct {
	io.ReadCloser
	left            int64
	stop, over, end func()
}

func (b *body) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if b.left >= 0 {
		if b.left -= int64(n); b.left < 0 {
			b.left = 0
			b.over()
			return 0, errTooLarge
		}
	}
	if err != nil && b.end != nil {
		b.end()
	}
	return n, err
}

func (b *body) Close() error {
	b.stop()
	return b.ReadCloser.Close()
}
