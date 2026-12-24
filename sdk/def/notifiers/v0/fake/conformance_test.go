// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The fake passes the guard half of the suite, which aiops/notifications has to pass.
func TestGuard(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		tf, tp := tenantsfake.New()
		f, p := fake.NewWithTenants()
		kerneltest.Mount(root, tp)
		return conformance.Dispatcher(root.Plugin(p, nil), conformance.Site{Tenants: tf, Elapse: func(t *testing.T) {
			t.Helper()
			if err := f.Elapse(); err != nil {
				t.Log(err)
			}
		}}), root
	})
}

// board is a notifier that keeps its messages on a board, which the test reads as a person would.
type board struct {
	c        *kernel.Context
	can      notifiers.Capabilities
	personal bool // it takes pages alone

	mu       sync.Mutex
	messages []conformance.Message
	ids      map[string]string // by tenant and dedupe key
}

func (b *board) Capabilities() notifiers.Capabilities { return b.can }

func (b *board) Send(ctx context.Context, n notifiers.Notification) (string, error) {
	leave, ok := b.c.Enter()
	if !ok {
		return "", kernel.ErrInactive
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if b.personal && n.Recipient == nil {
		return "", errors.New("the board has no place for a notice")
	}
	h, _ := tenants.FromContext(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	key := h.Tenant() + "/" + n.DedupeKey
	if id := b.ids[key]; id != "" {
		return id, nil
	}
	m := conformance.Message{Under: n.ReplyTo, Text: strings.Join([]string{n.IncidentKey, n.Title, n.Body, fmt.Sprint(n.Fields, n.Actions)}, "\n")}
	if n.Recipient != nil {
		m.To = n.Recipient.Address
	}
	if n.Update {
		m.ID, m.Under = n.ReplyTo, ""
		b.messages[slices.IndexFunc(b.messages, func(o conformance.Message) bool { return o.ID == n.ReplyTo })] = m
	} else {
		m.ID = fmt.Sprintf("m-%d", len(b.messages)+1)
		b.messages = append(b.messages, m)
	}
	b.ids[key] = m.ID
	return m.ID, nil
}

// mounts registers b under name.
func (b *board) mounts(name string, receives ...notifiers.Class) kernel.Plugin {
	b.ids = map[string]string{}
	return kernel.Define(kernel.Plugin{ID: "test/board-" + name, Inject: []kernel.Dep{kernel.Need(notifiers.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			b.c = c
			return notifiers.Key.Of(c).Register(c, name, notifiers.Options{Receives: receives}, b)
		}})
}

// A notifier passes the obligations half under the fake, with all that it can report and with
// nothing.
func TestObligations(t *testing.T) {
	for name, can := range map[string]notifiers.Capabilities{"everything": {Threads: true, Updates: true, Actions: true, Direct: true}, "nothing": {}, "one person": {Direct: true}} {
		t.Run(name, func(t *testing.T) {
			conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
				root := kerneltest.New(t)
				b, receives := &board{can: can}, []notifiers.Class{notifiers.Digest, notifiers.Page}
				if b.personal = name == "one person"; b.personal {
					receives = receives[1:]
				}
				return conformance.Contribution(root.Plugin(b.mounts("board", receives...), nil), func() []conformance.Message {
					b.mu.Lock()
					defer b.mu.Unlock()
					return slices.Clone(b.messages)
				}), root
			})
		})
	}
}

// racy is a notifier that looks for the key, posts, and notes the key only then.
type racy struct {
	mu   sync.Mutex
	next int
	ids  map[string]string
}

func (*racy) Capabilities() notifiers.Capabilities { return notifiers.Capabilities{} }

func (r *racy) Send(ctx context.Context, n notifiers.Notification) (string, error) {
	h, _ := tenants.FromContext(ctx)
	key := h.Tenant() + "/" + n.DedupeKey
	r.mu.Lock()
	id := r.ids[key]
	r.mu.Unlock()
	if id != "" {
		return id, nil
	}
	time.Sleep(20 * time.Millisecond)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.next++
	r.ids[key] = fmt.Sprint("m-", r.next)
	return r.ids[key], nil
}

// racyRun marks the second process of the test, in which the suite runs and fails.
const racyRun = "AIOPS_NOTIFIERS_RACY"

// The methods of a notifier may be called at once, and one key is one message then too.
func TestTheSuiteRefusesARacyNotifier(t *testing.T) {
	if os.Getenv(racyRun) != "" {
		conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
			root := kerneltest.New(t)
			return conformance.Contribution(root.Plugin(kernel.Define(kernel.Plugin{ID: "test/racy", Inject: []kernel.Dep{kernel.Need(notifiers.Key)},
				Apply: func(c *kernel.Context, _ any) error {
					return notifiers.Key.Of(c).Register(c, "racy", notifiers.Options{Receives: notifiers.Classes()[:1]}, &racy{ids: map[string]string{}})
				}}), nil)), root
		})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestTheSuiteRefusesARacyNotifier$/^resend-at-once$", "-test.v")
	cmd.Env = append(os.Environ(), racyRun+"=1")
	if out, _ := cmd.CombinedOutput(); !strings.Contains(string(out), "notifiers/resend-at-once: ") {
		t.Errorf("the suite passes a notifier that sends one key twice when two come at once:\n%s", out)
	}
}

// A test of a notifier or of a consumer reads what was sent.
func TestRecords(t *testing.T) {
	f, p := fake.New()
	root := kerneltest.New(t)
	b := &board{can: notifiers.Capabilities{Direct: true}}
	kerneltest.Mount(root, p, b.mounts("board", notifiers.Incident))
	_, _, reg := deftest.Consume(t, root, notifiers.Key)
	ctx := tenantsfake.As(t.Context(), "acme")
	n := notifiers.Notification{Class: notifiers.Incident, Kind: "incident.opened", Target: "board", IncidentKey: "service:billing", DedupeKey: "k1", Title: "from bob@example.org"}
	id, err := reg.Notify(ctx, n)
	got := f.Sent()
	if err != nil || len(got) != 1 || got[0].Tenant != "acme" || got[0].Name != "board" || got[0].ID != id || !strings.HasPrefix(got[0].Notification.Title, "from email-") {
		t.Fatalf("Notify = %q, %v and Sent = %+v", id, err, got)
	}
	if again, err := f.Notify(ctx, n); err != nil || again != id {
		t.Errorf("Notify of the fake = %q, %v; want %q", again, err, id)
	}
	f.Disable("", "acme")
	if _, err := f.Notify(ctx, n); err == nil {
		t.Error("a disabled row is notified")
	}
	if names := f.Inventory(); !slices.Equal(names, []string{"board"}) {
		t.Errorf("Inventory = %v", names)
	}
	if calls := f.TenantCalls(); len(calls) != 3 || calls[0].Tenant != "acme" || calls[0].Method != "Notify" {
		t.Errorf("TenantCalls = %+v, want three of Notify for acme", calls)
	}
}
