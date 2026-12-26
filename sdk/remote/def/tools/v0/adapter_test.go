// SPDX-License-Identifier: Apache-2.0

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// wire is a session and a call path in one: what crosses it is encoded and decoded again, and an
// error is its status and its trailer, as the two ends of the protocol have it.
type wire struct {
	c      *kernel.Context
	reg    remote.Registration
	target any
	asked  atomic.Int64 // the calls of Describe
}

func (w *wire) Register(_ *kernel.Context, r remote.Registration, target any) error {
	w.reg, w.target = r, target
	return nil
}
func (w *wire) Names(string) []string { return []string{w.reg.Name} }
func (*wire) Callback(context.Context, string, string, []byte, []byte) ([]byte, error) {
	return nil, errors.ErrUnsupported
}

type trailers struct {
	grpc.ServerTransportStream
	metadata.MD
}

func (t trailers) SetTrailer(m metadata.MD) error {
	for k, v := range m {
		t.MD[k] = v
	}
	return nil
}

// ended is the end of a call as the kernel side reads it.
type ended struct {
	error
	name string
}

func (e ended) ErrorName() string { return e.name }

func (w *wire) Invoke(ctx context.Context, effect uint64, method string, in, out any) error {
	leave, ok := w.c.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if _, ok := ctx.Deadline(); !ok || effect != 7 {
		return fmt.Errorf("a call of %s for the effect %d, with a deadline: %v", method, effect, ok)
	}
	b, err := proto.Marshal(in.(proto.Message))
	if err != nil {
		return err
	}
	md := trailers{MD: metadata.MD{}}
	// The handler has the deadline of the call, and no value of the kernel process.
	at, _ := ctx.Deadline()
	far, cancel := context.WithDeadline(grpc.NewContextWithServerTransportStream(context.Background(), md), at)
	defer cancel()
	defer context.AfterFunc(ctx, cancel)()
	s := server{func(context.Context, string) (any, error) { return w.target, nil }}
	var reply proto.Message
	switch method {
	case Tool_Describe_FullMethodName:
		w.asked.Add(1)
		reply, err = s.Describe(far, &DescribeRequest{})
	case Tool_Invoke_FullMethodName:
		req := new(InvokeRequest)
		if err := proto.Unmarshal(b, req); err != nil {
			return err
		}
		reply, err = s.Invoke(far, req)
	default:
		return errors.New("no method " + method)
	}
	if far.Err() != nil { // at the deadline of ctx, whose own timer may be a moment later
		<-ctx.Done()
	}
	if ctx.Err() != nil {
		return remote.Status{Code: remote.StatusOf(ctx.Err()).Code, Message: "over"}.Err()
	}
	if err != nil {
		return ended{remote.Status{Code: codes.Unknown, Message: err.Error()}.Err(), strings.Join(md.Get(remote.MetadataError), "")}
	}
	if b, err = proto.Marshal(reply); err != nil {
		return err
	}
	return proto.Unmarshal(b, out.(proto.Message))
}

// far is a tool of the plugin process and the system that it reads.
type far struct {
	mu            sync.Mutex
	broken, lacks bool
	stall         chan struct{}
}

func (f *far) set(do func()) { f.mu.Lock(); defer f.mu.Unlock(); do() }

// Describe reads what the tenant has by a callback, so it asks for nothing but whether one is asked for.
func (f *far) Describe(ctx context.Context) (*def.ToolSpec, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := &def.ToolSpec{Name: "far", Description: "Reads.", Effects: def.Read, Signal: def.Metrics, Dialect: "PromQL", ScopeNote: "hosts", Prerequisites: []string{"a store"}, Permission: tenants.IncidentsView,
		Params: json.RawMessage(`{"type":"object","required":["operation"],"properties":{"operation":{"type":"string","enum":["one"]},"q":{"type":"string"}}}`), Operations: []def.Operation{{Name: "one", Needs: []string{"q"}}}}
	if _, asked := tenants.FromContext(ctx); asked && f.lacks {
		return nil, fmt.Errorf("no store: %w", def.ErrPrerequisite)
	}
	return s, nil
}

func (f *far) Invoke(ctx context.Context, r *def.InvokeRequest) (*def.InvokeResult, error) {
	f.mu.Lock()
	broken, stall := f.broken, f.stall
	f.mu.Unlock()
	if stall != nil {
		select {
		case <-stall:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	switch {
	case broken:
		return nil, fmt.Errorf("the store is away: %w", def.ErrUnavailable)
	case strings.Contains(string(r.Args), "too much"):
		return &def.InvokeResult{Status: def.Refused, Body: "Ask for less."}, nil
	}
	return &def.InvokeResult{Status: def.OK, Body: "1", Notes: []string{"more"}, Reference: &def.Reference{Query: "up", From: time.Unix(60, 0).UTC()}}, nil
}

// A tool passes the obligations half of the suite through both halves of the adapter, with a far end that breaks and
// stalls: its spec crosses once, the question for a tenant is a call of its own, and a store that is away is still
// told from a tool that failed.
func TestSuiteThroughTheAdapter(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root, f, w := kerneltest.New(t), &far{}, &wire{}
		p := kernel.Define(kernel.Plugin{ID: "test/proxied", Inject: []kernel.Dep{kernel.Need(def.Key)}, Apply: func(c *kernel.Context, _ any) error {
			w.c = c
			if err := (registry{w}).Register(c, "far", def.Options{Pillars: []string{"incident"}}, f); err != nil {
				return err
			}
			o, x, err := NewTool(w, 7, w.reg.Spec)
			if err != nil {
				return err
			}
			if len(o.Pillars) != 1 || o.Pillars[0] != "incident" {
				t.Errorf("the options cross as %+v", o)
			}
			return def.Key.Of(c).Register(c, w.reg.Name, o, x)
		}})
		return conformance.Contribution(root.Plugin(p, nil), conformance.World{
			Calls:   []def.InvokeRequest{{Name: "far", Args: json.RawMessage(`{"operation":"one","q":"up"}`)}},
			Refused: []def.InvokeRequest{{Name: "far", Args: json.RawMessage(`{"operation":"one","q":"too much"}`)}},
			Break:   func() { f.set(func() { f.broken = true }) },
			Stall: func() func() {
				ch := make(chan struct{})
				f.set(func() { f.stall = ch })
				return func() { close(ch) }
			}}), root
	})
}

// The prerequisites are asked for a tenant alone, and the tool that lacks one is known by that error.
func TestThePrerequisitesOfARemoteTool(t *testing.T) {
	root, f, w := kerneltest.New(t), &far{lacks: true}, &wire{}
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/holder", Apply: func(c *kernel.Context, _ any) error {
		w.c = c
		return registry{w}.Register(c, "far", def.Options{}, f)
	}}))
	_, x, err := NewTool(w, 7, w.reg.Spec)
	if err != nil {
		t.Fatal(err)
	}
	within, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if s, err := x.Describe(within); err != nil || s.Name != "far" || w.asked.Load() != 0 {
		t.Errorf("the spec = %+v, %v after %d calls, want it from the registration", s, err, w.asked.Load())
	}
	if _, err := x.Describe(tenantsfake.As(within, "acme")); !errors.Is(err, def.ErrPrerequisite) || w.asked.Load() != 1 {
		t.Errorf("for a tenant that lacks a store: %v after %d calls", err, w.asked.Load())
	}
	f.set(func() { f.broken = true })
	_, err = x.Invoke(tenantsfake.As(within, "acme"), &def.InvokeRequest{Name: "far", Args: json.RawMessage(`{}`)})
	if got := def.Answer(nil, err); got.Status != def.Unavailable || !strings.Contains(got.Body, "the store is away") {
		t.Errorf("a store that is away reads as %+v", got)
	}
}

// A spec that no tool of an SDK writes is refused where it is registered.
func TestAForeignSpecIsRefused(t *testing.T) {
	for name, spec := range map[string][]byte{"no message": {0xff}, "too long": make([]byte, 256<<10+1)} {
		if _, _, err := NewTool(&wire{}, 7, spec); !errors.Is(err, def.ErrSpec) {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, x, err := NewTool(&wire{}, 7, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := x.Describe(t.Context()); s.Check() == nil {
		t.Errorf("a registration with no spec has %+v, which a dispatcher takes", s)
	}
	if err := (registry{&wire{}}).Register(nil, "x", def.Options{}, nil); !errors.Is(err, def.ErrSpec) {
		t.Errorf("no tool: %v", err)
	}
}
