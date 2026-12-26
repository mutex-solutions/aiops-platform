// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	metricsv1 "go.opentelemetry.io/proto/otlp/metrics/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"

	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	tracer "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remotemetrics "github.com/mutex-solutions/aiops-platform/sdk/remote/def/metrics/v0"
)

// letters is a client whose records are strings, which writes to the log that it returns.
func letters(export func(ctx context.Context, data string) error) (*client[string], *bytes.Buffer) {
	log := &bytes.Buffer{}
	return &client[string]{what: "letters", log: slog.New(slog.NewTextHandler(log, nil)),
		encode: func(vs []string) proto.Message { return wrapperspb.Bytes([]byte(strings.Join(vs, ""))) },
		export: func(ctx context.Context, b []byte) error {
			v := new(wrapperspb.BytesValue)
			if err := proto.Unmarshal(b, v); err != nil {
				return err
			}
			return export(ctx, string(v.Value))
		}}, log
}

// An export that the kernel refused before it read it goes with the next one. One that may
// have arrived is not sent twice, since a counter would count twice, and the log says how
// many records were lost, once a minute at most.
func TestARefusedExportWaits(t *testing.T) {
	for _, tc := range []struct {
		name  string
		err   error
		waits bool
	}{
		{"no provider in the kernel", remote.Status{Code: codes.FailedPrecondition, Reason: remote.ReasonInactive}.Err(), true},
		{"too many callbacks in flight", remote.Status{Code: codes.ResourceExhausted, Reason: remote.ReasonBound}.Err(), true},
		{"the end of the activation", context.Canceled, true},
		{"no answer in time", context.DeadlineExceeded, false},
		{"outside the manifest", remote.Status{Code: codes.PermissionDenied, Reason: remote.ReasonGateCheck9}.Err(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			fails := tc.err
			b, log := letters(func(ctx context.Context, data string) error {
				if d, ok := ctx.Deadline(); !ok || time.Until(d) > exportBound {
					t.Errorf("an export has the deadline %v", d)
				}
				got = append(got, data)
				return fails
			})
			b.flush(t.Context()) // with nothing to send
			b.add("a")
			b.add("b")
			b.flush(t.Context())
			b.add("c")
			b.flush(t.Context())
			fails = nil
			b.add("d")
			b.flush(t.Context())
			b.flush(t.Context())
			want, lines := []string{"ab", "c", "d"}, 1
			if tc.waits {
				want, lines = []string{"ab", "abc", "abcd"}, 0
			}
			if !slices.Equal(got, want) || strings.Count(log.String(), "dropped") != lines || lines > 0 && !strings.Contains(log.String(), "of=letters records=2 error=") {
				t.Errorf("the exports are %q, want %q, and the log is\n%s", got, want, log)
			}
			if b.said = time.Now().Add(-lossEvery); lines > 0 {
				b.flush(t.Context())
				if !strings.Contains(log.String(), "of=letters records=1 error=") {
					t.Errorf("the later loss is not logged a minute after the first:\n%s", log)
				}
			}
		})
	}
}

// What does not fit one frame waits for the next export, and a record that fits none is
// dropped and holds up nothing.
func TestAnExportFitsItsFrame(t *testing.T) {
	var got []int
	b, log := letters(func(_ context.Context, data string) error { got = append(got, len(data)); return nil })
	for _, size := range []int{1, exportBytes / 2, exportBytes / 2, exportBytes + 1, 3} {
		b.add(strings.Repeat("x", size))
	}
	for range 5 {
		b.flush(t.Context())
	}
	if want := []int{1 + exportBytes/2, exportBytes / 2, 3}; !slices.Equal(got, want) || !strings.Contains(log.String(), `records=1 error="one record is over the bound of a frame"`) {
		t.Errorf("the exports hold %v bytes, want %v, and the log is\n%s", got, want, log)
	}
}

// session answers each callback with no error and keeps its payload.
type session struct {
	remote.Session
	mu  sync.Mutex
	got [][]byte
}

func (s *session) Callback(_ context.Context, _, _ string, payload, _ []byte) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = append(s.got, payload)
	return nil, nil
}

// The two clients keep the contracts of their definitions as far as a plugin process can:
// what Register and Record refuse, one instrument for an equal description, the effect of a
// metric that leaves with its fiber, nothing to read there, and ErrInactive once the
// provider is released.
func TestTheClientsKeepTheirContracts(t *testing.T) {
	root, err := kernel.New(kernel.Config{LoadDeadline: 5 * time.Second, DrainDeadline: 5 * time.Second, DisposeDeadline: 5 * time.Second,
		ArchiveLimit: 16, EventWindow: 64, ObserverQueue: 1024, OwnerInbox: 64, TerminalLimit: 16})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	defer root.Close(ctx)
	run := func(p kernel.Plugin) *kernel.Fiber {
		t.Helper()
		f := root.Context().Plugin(kernel.Define(p), nil)
		if err := f.Await(ctx); err != nil {
			t.Fatal(err)
		}
		return f
	}
	end := func(f *kernel.Fiber) {
		t.Helper()
		if err := errors.Join(f.Dispose(ctx), f.Await(ctx)); err != nil {
			t.Fatal(err)
		}
	}
	s := &session{}
	provider := func(a remote.Adapter) *kernel.Fiber {
		return run(kernel.Plugin{ID: "remotehost/" + a.Definition(), Provides: []kernel.AnyKey{a.Key()}, Inject: []kernel.Dep{kernel.Need(kernel.LoggerKey)},
			Apply: func(c *kernel.Context, _ any) error { return a.Provide(c, s) }})
	}
	of := []*kernel.Fiber{provider(Metrics), provider(Tracer)}

	var m metrics.Metrics
	var tr tracer.Tracer
	var fiber *kernel.Context
	desc := metrics.Desc{Name: "aiops_cross_calls_total", Kind: metrics.Counter, Keys: []string{"op"}}
	needs := []kernel.Dep{kernel.Need(metrics.Key), kernel.Need(tracer.Key)}
	user := run(kernel.Plugin{ID: "acme/echo", Inject: needs, Apply: func(c *kernel.Context, _ any) error {
		m, tr, fiber = metrics.Key.Of(c), tracer.Key.Of(c), c
		return nil
	}})
	i, err := m.Register(fiber, desc)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := m.Register(fiber, desc); err != nil || again != i {
		t.Errorf("an equal description gives another instrument: %v", err)
	}
	other := desc
	other.Help = "another"
	for name, d := range map[string]metrics.Desc{"one that differs": other, "a malformed one": {Name: "x", Kind: metrics.Gauge}} {
		if _, err := m.Register(fiber, d); !errors.Is(err, metrics.ErrDesc) {
			t.Errorf("%s: %v, want ErrDesc", name, err)
		}
	}
	if err := tr.Record(ctx, tracer.SpanData{}); !errors.Is(err, tracer.ErrSpan) {
		t.Errorf("a malformed span: %v, want ErrSpan", err)
	}
	i.Record(ctx, 1, "of the first fiber")
	series, err := m.Gather(ctx)
	found, terr := tr.Finished(ctx)
	if len(series) != 0 || len(found) != 0 || len(m.Inventory()) != 0 || err != nil || terr != nil {
		t.Errorf("a plugin process reads %v, %v, %v, %v and %v", series, m.Inventory(), found, err, terr)
	}
	effects, err := user.Effects(ctx)
	if err != nil || !slices.Contains(effects, metrics.Label(desc.Name)) {
		t.Errorf("the ledger of the fiber holds no effect of the metric: %v, %v", effects, err)
	}
	end(user)
	i.Record(ctx, 2, "of a fiber that left")
	if _, err := m.Register(fiber, desc); !errors.Is(err, kernel.ErrInactiveEffect) {
		t.Errorf("Register on a fiber that left: %v, want ErrInactiveEffect", err)
	}

	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		s.mu.Lock()
		got := slices.Clone(s.got)
		s.mu.Unlock()
		if len(got) > 0 {
			in, data := new(remotemetrics.ExportRequest), new(metricsv1.MetricsData)
			if err := errors.Join(proto.Unmarshal(got[0], in), proto.Unmarshal(in.Data, data)); err != nil || strings.Count(data.String(), "of the first fiber") != 1 || strings.Contains(data.String(), "that left") {
				t.Errorf("the export is %v, %v", data, err)
			}
			break
		}
		if time.Now().After(end) {
			t.Fatal("no export came")
		}
	}

	for _, f := range of {
		end(f)
	}
	at := time.Now()
	_, gathered := m.Gather(ctx)
	_, finished := tr.Finished(ctx)
	_, registered := m.Register(fiber, desc)
	recorded := tr.Record(ctx, tracer.SpanData{Trace: [16]byte{1}, Span: [8]byte{1}, Name: "x", Start: at, End: at})
	for name, err := range map[string]error{"Register": registered, "Gather": gathered, "Record": recorded, "Finished": finished} {
		if !errors.Is(err, kernel.ErrInactive) {
			t.Errorf("%s once the provider is released: %v, want ErrInactive", name, err)
		}
	}
}
