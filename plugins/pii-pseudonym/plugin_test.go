// SPDX-License-Identifier: Apache-2.0

package piipseudonym_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	piipseudonym "github.com/mutex-solutions/aiops-platform/plugins/pii-pseudonym"
	pii "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// store is the secrets of a site, which several processes share.
type store struct {
	mu   sync.Mutex
	held map[string][]byte
}

func (s *store) salt(tenant string) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return bytes.Clone(s.held[tenant+"/salt"])
}

func (s *store) set(tenant string, salt []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.held[tenant+"/salt"] = salt
}

// process is the view that one process has of the store: read runs after each Get of it, and
// write before each Put.
type process struct {
	*store
	read  func()
	write func() error
}

func (p *process) Get(ctx context.Context, name string) ([]byte, error) {
	h, _ := tenants.FromContext(ctx)
	p.mu.Lock()
	b, ok := p.held[h.Tenant()+"/"+name]
	p.mu.Unlock()
	if p.read != nil {
		p.read()
	}
	if !ok {
		return nil, secrets.ErrNotFound
	}
	return bytes.Clone(b), nil
}

func (p *process) Put(ctx context.Context, name string, value []byte) error {
	if p.write != nil {
		if err := p.write(); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	h, _ := tenants.FromContext(ctx)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.held[h.Tenant()+"/"+name] = bytes.Clone(value)
	return nil
}

func (p *process) PutIfAbsent(ctx context.Context, name string, value []byte) ([]byte, error) {
	if p.write != nil {
		if err := p.write(); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	h, _ := tenants.FromContext(ctx)
	p.mu.Lock()
	defer p.mu.Unlock()
	key := h.Tenant() + "/" + name
	if held, ok := p.held[key]; ok {
		return bytes.Clone(held), nil
	}
	p.held[key] = bytes.Clone(value)
	return bytes.Clone(value), nil
}

func (p *process) Delete(context.Context, string) error { return errors.ErrUnsupported }

func newStore() *store { return &store{held: map[string][]byte{}} }

// start mounts the row in a process of its own.
func start(t *testing.T, p *process, cfg any) pii.PII {
	t.Helper()
	root := kerneltest.New(t)
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/secrets", Provides: []kernel.AnyKey{secrets.Key},
		Apply: func(c *kernel.Context, _ any) error { return secrets.Key.Provide(c, p) }}))
	if err := root.Plugin(piipseudonym.Plugin, cfg).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	var v pii.PII
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/consumer", Inject: []kernel.Dep{kernel.Need(pii.Key)},
		Apply: func(c *kernel.Context, _ any) error { v = pii.Key.Of(c); return nil }}))
	return v
}

func acme(t *testing.T) context.Context { return tenantsfake.As(t.Context(), "acme") }

// want is the pseudonym of ADR-066 decision 14, from its words.
func want(salt []byte, kind, form string) string {
	m := hmac.New(sha256.New, salt)
	m.Write(append(append([]byte(kind), 0), form...))
	return kind + "-" + strings.ToLower(base32.StdEncoding.EncodeToString(m.Sum(nil)))[:16]
}

func TestThePseudonymIsAnHMACUnderTheSaltOfTheTenant(t *testing.T) {
	s := newStore()
	v := start(t, &process{store: s}, nil)
	got, err := v.Scrub(acme(t), "Bob@Example.org")
	salt := s.salt("acme")
	if err != nil || len(salt) != 32 || got != want(salt, "email", "bob@example.org") {
		t.Fatalf("Scrub = %q, %v under the salt %x; want %s", got, err, salt, want(salt, "email", "bob@example.org"))
	}
	if other, err := v.Scrub(tenantsfake.As(t.Context(), "globex"), "bob@example.org"); err != nil || other == got || bytes.Equal(s.salt("globex"), salt) {
		t.Errorf("for another tenant Scrub = %q, %v; want a pseudonym under a salt of its own", other, err)
	}
	// A salt that is rotated counts from the next call on.
	next := bytes.Repeat([]byte{7}, 32)
	s.set("acme", next)
	if got, err := v.Scrub(acme(t), "+44 20 7946 0958"); err != nil || got != want(next, "phone", "442079460958") {
		t.Errorf("after a rotation Scrub = %q, %v; want %s", got, err, want(next, "phone", "442079460958"))
	}
}

func TestNoSaltNoText(t *testing.T) {
	down := errors.New("the store is down")
	for name, c := range map[string]struct {
		salt []byte
		p    process
	}{
		"a salt that is cut":      {salt: []byte("short")},
		"an empty salt":           {salt: []byte{}},
		"a draft that is cut":     {salt: []byte("draft 123")},
		"no salt and no write":    {p: process{write: func() error { return down }}},
		"a salt of another shape": {salt: append([]byte("drafts"), make([]byte, 32)...)},
	} {
		t.Run(name, func(t *testing.T) {
			p := c.p
			p.store = newStore()
			if c.salt != nil {
				p.set("acme", c.salt)
			}
			v := start(t, &p, nil)
			for _, text := range []string{"bob@example.org", "nothing to scrub", ""} {
				got, err := v.Scrub(acme(t), text)
				if got != "" || err == nil || strings.Contains(err.Error(), "bob") {
					t.Errorf("Scrub(%q) = %q, %v; want an error alone", text, got, err)
				}
			}
			if c.salt != nil && !bytes.Equal(p.salt("acme"), c.salt) {
				t.Errorf("the row wrote %q over what it found", p.salt("acme"))
			}
		})
	}
	// A tenant whose first salt is slower than its caller's deadline gives no text.
	p := &process{store: newStore(), write: func() error { time.Sleep(100 * time.Millisecond); return nil }}
	ctx, cancel := context.WithTimeout(acme(t), 50*time.Millisecond)
	defer cancel()
	if got, err := start(t, p, nil).Scrub(ctx, "bob@example.org"); got != "" || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Scrub under a deadline that ends first = %q, %v", got, err)
	}
}

// A process of 0.1 that ended too early left its salt as a draft. Its texts and those of a process of
// 0.1 beside this one are under the salt that follows the prefix, so it is that one here too, and
// nothing is written: neither over it, nor over a salt that somebody puts there meanwhile. The same
// holds for a draft that comes between the read and the write of a first text.
func TestADraftIsTheSaltThatFollowsIt(t *testing.T) {
	salt := bytes.Repeat([]byte{7}, 32)
	held := append([]byte("draft "), salt...)
	s := newStore()
	s.set("acme", held)
	late := newStore()
	for name, p := range map[string]*process{
		"left behind": {store: s, write: func() error { return errors.New("the row writes") }},
		"in between":  {store: late, write: func() error { late.set("acme", held); return nil }},
	} {
		v := start(t, p, nil)
		for range 2 {
			if got, err := v.Scrub(acme(t), "bob@example.org"); err != nil || got != want(salt, "email", "bob@example.org") {
				t.Errorf("%s: Scrub = %q, %v; want the pseudonym under the salt of the draft", name, got, err)
			}
		}
		if got := p.salt("acme"); !bytes.Equal(got, held) {
			t.Errorf("%s: the store holds %q, want the draft as it was", name, got)
		}
	}
}

// A slow store does not cost the first text of a tenant: the text waits for the salt, and then
// uses the salt that stays.
func TestASlowFirstSaltStillGivesTheText(t *testing.T) {
	s, entered, release := newStore(), make(chan struct{}), make(chan struct{})
	var once sync.Once
	p := &process{store: s, write: func() error {
		once.Do(func() { close(entered); <-release })
		return nil
	}}
	v := start(t, p, nil)
	done := make(chan struct{})
	var got string
	var err error
	go func() {
		defer close(done)
		got, err = v.Scrub(acme(t), "bob@example.org")
	}()
	select {
	case <-entered:
	case <-t.Context().Done():
		t.Fatal("the first salt was never written")
	}
	close(release)
	<-done
	if salt := s.salt("acme"); err != nil || len(salt) != 32 || got != want(salt, "email", "bob@example.org") {
		t.Errorf("Scrub = %q, %v under the salt %x", got, err, salt)
	}
}

// Three processes get the first texts of a tenant at once. Two find no salt, and the one that is
// slower writes after the other has returned and made its salt the one that stays. All give one
// pseudonym.
func TestTheFirstTextsOfATenantInSeveralProcesses(t *testing.T) {
	s := newStore()
	var both sync.WaitGroup
	both.Add(2)
	first := func() func() { return sync.OnceFunc(func() { both.Done(); both.Wait() }) }
	quick := &process{store: s, read: first()}
	late := make(chan struct{})
	slow := &process{store: s, read: first(), write: func() error { <-late; return nil }}
	views := []pii.PII{start(t, quick, nil), start(t, slow, nil), start(t, &process{store: s}, nil)}
	got := make([]string, len(views))
	errs := make([]error, len(views))
	quickDone := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		got[0], errs[0] = views[0].Scrub(acme(t), "bob@example.org")
		close(quickDone)
	})
	wg.Go(func() { got[1], errs[1] = views[1].Scrub(acme(t), "bob@example.org") })
	wg.Go(func() {
		<-quickDone
		close(late)
		got[2], errs[2] = views[2].Scrub(acme(t), "bob@example.org")
	})
	wg.Wait()
	after, err := views[0].Scrub(acme(t), "bob@example.org")
	for i, g := range got {
		if errs[i] != nil || g != after || err != nil || !strings.HasPrefix(g, "email-") {
			t.Errorf("process %d gave %s, %v, and the salt that stays gives %s, %v", i, g, errs[i], after, err)
		}
	}
}

func TestConfig(t *testing.T) {
	v := start(t, &process{store: newStore()}, map[string]any{"patterns": []any{map[string]any{"kind": "badge", "re": `\bE\d{5}\b`}}})
	if got, err := v.Scrub(acme(t), "badge E12345"); err != nil || !strings.HasPrefix(got, "badge badge-") {
		t.Errorf("Scrub = %q, %v; want the pattern of the row", got, err)
	}
	for _, p := range []map[string]any{{"kind": "badge", "re": "x*"}, {"kind": "Badge", "re": "x"}, {"kind": "badge", "re": "("}, {"re": "x"}, {"kind": "badge"}} {
		if _, err := piipseudonym.Plugin.Decode(map[string]any{"patterns": []any{p}}); err == nil || !strings.Contains(err.Error(), "patterns[0]") {
			t.Errorf("the pattern %v: %v; want a refusal that names it", p, err)
		}
	}
}
