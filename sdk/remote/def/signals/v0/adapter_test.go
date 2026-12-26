// SPDX-License-Identifier: Apache-2.0

package signals

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// wire is a session and a call path in one: what crosses it is encoded and decoded again, and an
// error is its status and its trailer. With reply it stands for an instance that answers that.
type wire struct {
	c      *kernel.Context
	reg    remote.Registration
	target any
	reply  []byte
}

func (w *wire) Register(_ *kernel.Context, r remote.Registration, target any) error {
	w.reg, w.target = r, target
	return nil
}

func (w *wire) Names(string) []string { return []string{w.reg.Name} }

func (*wire) Callback(context.Context, string, string, []byte, []byte) ([]byte, error) {
	return nil, errors.ErrUnsupported
}

type trailers struct{ metadata.MD }

func (trailers) Method() string               { return "" }
func (trailers) SetHeader(metadata.MD) error  { return nil }
func (trailers) SendHeader(metadata.MD) error { return nil }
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
	if err := ctx.Err(); err != nil {
		return err
	}
	if effect != 7 || method != "/aiops.def.signals.v0.Ingest/Parse" {
		return fmt.Errorf("a call of %s for the effect %d", method, effect)
	}
	b, err := proto.Marshal(in.(proto.Message))
	if err != nil {
		return err
	}
	req, md := new(ParseRequest), trailers{metadata.MD{}}
	if err := proto.Unmarshal(b, req); err != nil {
		return err
	}
	if w.reply != nil {
		return proto.Unmarshal(w.reply, out.(proto.Message))
	}
	reply, err := server{func(context.Context, string) (any, error) { return w.target, nil }}.Parse(grpc.NewContextWithServerTransportStream(ctx, md), req)
	if err != nil {
		err = remote.Status{Code: codes.Unknown, Message: err.Error()}.Err()
		if n := md.Get(remote.MetadataError); len(n) > 0 {
			return ended{err, n[0]}
		}
		return err
	}
	if b, err = proto.Marshal(reply); err != nil {
		return err
	}
	return proto.Unmarshal(b, out.(proto.Message))
}

// parser is a contribution in the plugin process.
type parser struct {
	routes *def.RouteList
	parse  func(*def.RawGroup) (*def.Parsed, error)
}

func (p parser) Routes(context.Context) (*def.RouteList, error) { return p.routes, nil }
func (p parser) Parse(_ context.Context, raw *def.RawGroup) (*def.Parsed, error) {
	return p.parse(raw)
}

func plain() *def.RouteList {
	return &def.RouteList{Routes: []def.Route{{Family: "sample", Auth: def.Bearer(), DefaultLabelMap: def.SameNames()}}}
}

// sample reads the payload {"id": ..., "ok": ...}.
func sample(raw *def.RawGroup) (*def.Parsed, error) {
	var p struct {
		ID string `json:"id"`
		OK bool   `json:"ok"`
	}
	if err := def.Decode(raw.Body, &p); err != nil || p.ID == "" {
		return nil, fmt.Errorf("the sample: %w", errors.Join(err, def.ErrPayload))
	}
	s := def.Signal{Kind: def.Alert, State: def.Firing, SourceID: p.ID, IdempotencyKey: p.ID, Labels: map[string]string{"service": p.ID}}
	if p.OK {
		s.State = def.Resolved
	}
	return &def.Parsed{Signals: []def.Signal{s}}, nil
}

// proxied is a row whose contribution is on the other side of a wire.
func proxied(w *wire, p parser) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "test/proxied", Inject: []kernel.Dep{kernel.Need(def.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			w.c = c
			if err := (registry{w}).Register(c, "sample", p); err != nil {
				return err
			}
			i, err := NewIngest(w, 7, w.reg.Spec)
			if err != nil {
				return err
			}
			return def.Key.Of(c).Register(c, w.reg.Name, i)
		}})
}

// A parser passes the obligations half of the suite through both halves of the adapter.
func TestSuiteThroughTheAdapter(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		return conformance.Contribution(root.Plugin(proxied(&wire{}, parser{plain(), sample}), nil),
			conformance.Family{Firing: []byte(`{"id":"a"}`), Resolved: []byte(`{"id":"a","ok":true}`), Foreign: [][]byte{[]byte(`{}`)}}), root
	})
}

// fill gives each field of v, at every depth, a value of its own.
func fill(t testing.TB, v reflect.Value, n *int) {
	t.Helper()
	*n++
	switch x := v.Addr().Interface().(type) {
	case *time.Time:
		*x = time.Date(2026, 1, 2, 3, 4, 5, *n, time.UTC)
		return
	case *entity.Ref:
		ref, err := entity.Parse(fmt.Sprintf("host:ext/h%d", *n))
		if err != nil {
			t.Fatal(err)
		}
		*x = ref
		return
	case *def.Auth:
		s := def.Signature{}
		fill(t, reflect.ValueOf(&s).Elem(), n)
		*x = def.HMAC(s)
		return
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(fmt.Sprintf("v%d", *n))
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int64:
		v.SetInt(int64(*n))
	case reflect.Uint8:
		v.SetUint(uint64(*n % 256))
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(t, v.Elem(), n)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 2, 2))
		for i := range v.Len() {
			fill(t, v.Index(i), n)
		}
	case reflect.Map:
		v.Set(reflect.ValueOf(map[string]string{fmt.Sprintf("k%d", *n): "v"}))
	case reflect.Struct:
		for i := range v.NumField() {
			fill(t, v.Field(i), n)
		}
	default:
		t.Fatalf("no value of the type %s", v.Type())
	}
}

// Every field of a payload and of what it says crosses as it is, and so does none of them.
func TestEveryFieldCrosses(t *testing.T) {
	var n int
	raw, parsed, route := new(def.RawGroup), new(def.Parsed), new(def.Route)
	for _, v := range []any{raw, parsed, route} {
		fill(t, reflect.ValueOf(v).Elem(), &n)
	}
	w := &wire{}
	kerneltest.Mount(kerneltest.New(t), kernel.Define(kernel.Plugin{ID: "test/holder", Apply: func(c *kernel.Context, _ any) error { w.c = c; return nil }}))
	for _, want := range []*def.Parsed{parsed, {}, {Signals: []def.Signal{{}}, Snapshot: &def.Snapshot{}}} {
		var got *def.RawGroup
		if err := (registry{w}).Register(w.c, "x", parser{plain(), func(r *def.RawGroup) (*def.Parsed, error) { got = r; return want, nil }}); err != nil {
			t.Fatal(err)
		}
		i, err := NewIngest(w, 7, w.reg.Spec)
		if err != nil {
			t.Fatal(err)
		}
		reply := new(ParseReply) // of which Parse refuses these: no kind is called v11
		if err := w.Invoke(t.Context(), i.(ingest).effect, Ingest_Parse_FullMethodName, &ParseRequest{Raw: wireRawGroup(raw)}, reply); err != nil {
			t.Fatal(err)
		}
		p, err := readParsed(reply.GetParsed())
		if err != nil || !reflect.DeepEqual(p, want) || !reflect.DeepEqual(got, raw) {
			t.Errorf("Parse = %+v, %v of %+v; want %+v of %+v", p, err, got, want, raw)
		}
	}
	if got, err := readRoute(wireRoute(route)); err != nil || !reflect.DeepEqual(got, route) {
		t.Errorf("a route reads as %+v, %v; want %+v", got, err, route)
	}
	if want := (remote.Registration{Definition: "signals@0.1", Label: def.Label("x"), Name: "x", Spec: w.reg.Spec}); !reflect.DeepEqual(w.reg, want) {
		t.Errorf("the registration is %+v, want %+v", w.reg, want)
	}
}

// The routes of a spec are held to what the routes of a contribution in process are.
func TestTheSpecIsNotTrusted(t *testing.T) {
	good := func() *RegisterSpec {
		return &RegisterSpec{Routes: []*Route{{Family: "sample", Auth: &Auth{Kind: "bearer"}, Busy: 503}}}
	}
	if i, err := NewIngest(nil, 1, marshal(t, good())); err != nil {
		t.Fatal(err)
	} else if l, _ := i.Routes(t.Context()); l.Routes[0].BusyCode() != 503 {
		t.Errorf("the routes are %+v", l)
	}
	for name, change := range map[string]func(*RegisterSpec){
		"no route":                func(s *RegisterSpec) { s.Routes = nil },
		"no auth":                 func(s *RegisterSpec) { s.Routes[0].Auth = nil },
		"an unknown auth":         func(s *RegisterSpec) { s.Routes[0].Auth.Kind = "none" },
		"hmac with no signature":  func(s *RegisterSpec) { s.Routes[0].Auth.Kind = "hmac" },
		"bearer with a signature": func(s *RegisterSpec) { s.Routes[0].Auth.Signature = &Signature{Header: "X"} },
		"another busy answer":     func(s *RegisterSpec) { s.Routes[0].Busy = 200 },
		"a path of another row":   func(s *RegisterSpec) { s.Routes[0].Suffix = "../other" },
		"a path twice":            func(s *RegisterSpec) { s.Routes = append(s.Routes, s.Routes[0]) },
		"a map of what is lifted": func(s *RegisterSpec) {
			s.Routes[0].DefaultLabelMap = []*Rule{{To: "signal_type", From_: []string{"a"}}}
		},
		"a map from the job":       func(s *RegisterSpec) { s.Routes[0].DefaultLabelMap = []*Rule{{To: "service", From_: []string{"job"}}} },
		"a map to a key-only kind": func(s *RegisterSpec) { s.Routes[0].DefaultLabelMap = []*Rule{{Kind: "control", From_: []string{"a"}}} },
		"65 KiB": func(s *RegisterSpec) {
			s.Routes[0].DefaultLabelMap = []*Rule{{To: "service", From_: []string{strings.Repeat("a", 65<<10)}}}
		},
	} {
		s := good()
		change(s)
		if _, err := NewIngest(nil, 1, marshal(t, s)); !errors.Is(err, def.ErrRoute) && !errors.Is(err, def.ErrMap) {
			t.Errorf("%s: %v, want ErrRoute", name, err)
		}
	}
	for name, spec := range map[string][]byte{"no spec": nil, "no message": []byte("x")} {
		if _, err := NewIngest(nil, 1, spec); !errors.Is(err, def.ErrRoute) {
			t.Errorf("%s: %v, want ErrRoute", name, err)
		}
	}
}

func marshal(t testing.TB, m proto.Message) []byte {
	t.Helper()
	b, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// What an instance answers is no more than what a parser in process may say. An answer that is not
// in the form, or that Parsed.Check refuses, is an error of the row and not ErrPayload, so the payload
// is not given up for it. A field that the proto does not have, such as a tenant, is read by nobody.
func TestAnAnswerIsNotTrusted(t *testing.T) {
	w := &wire{}
	kerneltest.Mount(kerneltest.New(t), kernel.Define(kernel.Plugin{ID: "test/holder", Apply: func(c *kernel.Context, _ any) error { w.c = c; return nil }}))
	i := ingest{w, 7, plain()}
	alert := func() *Signal {
		return &Signal{Kind: "alert", State: "firing", SourceId: "a", IdempotencyKey: "a"}
	}
	for name, change := range map[string]func(*Parsed){
		"a time that is none":       func(p *Parsed) { p.Signals[0].StartsAt = "SECRET" },
		"an end that is none":       func(p *Parsed) { p.Signals[0].EndsAt = "2026-02-30T00:00:00Z" },
		"a snapshot of no time":     func(p *Parsed) { p.Snapshot = &Snapshot{TakenAt: "SECRET"} },
		"a target that is none":     func(p *Parsed) { p.Signals[0].Targets = []string{"SECRET"} },
		"a target of the tenant":    func(p *Parsed) { p.Signals[0].Targets = []string{"tenant:SECRET"} },
		"a time that has no JSON":   func(p *Parsed) { p.Signals[0].StartsAt = "9999-12-31T23:59:59-01:00" },
		"an unknown kind":           func(p *Parsed) { p.Signals[0].Kind = "SECRET" },
		"an alert that changes":     func(p *Parsed) { p.Signals[0].Change = &ChangeDetail{Outcome: "synced"} },
		"an id of a mebibyte":       func(p *Parsed) { p.Signals[0].SourceId = strings.Repeat("SECRET", 1<<18) },
		"an id with a NUL":          func(p *Parsed) { p.Signals[0].SourceId = "SECRET\x00" },
		"a count below zero":        func(p *Parsed) { p.Truncated = -1 },
		"complete, and not of what": func(p *Parsed) { p.CompleteSnapshot = true },
		"a key-only kind as target": func(p *Parsed) {
			p.Signals[0].Kind, p.Signals[0].Change, p.Signals[0].Targets = "change", &ChangeDetail{Outcome: "synced"}, []string{"control:c1"}
		},
		"a finding with no findings": func(p *Parsed) { p.Signals[0].Kind = "finding" },
	} {
		p := &Parsed{Signals: []*Signal{alert()}}
		change(p)
		w.reply = marshal(t, &ParseReply{Parsed: p})
		got, err := i.Parse(t.Context(), &def.RawGroup{})
		if got != nil || err == nil || errors.Is(err, def.ErrPayload) {
			t.Errorf("%s: Parse = %+v, %v; want an error of the row", name, got, err)
		}
		if err != nil && strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: the error says what the answer does: %v", name, err)
		}
	}
	w.reply = []byte{}
	if got, err := i.Parse(t.Context(), &def.RawGroup{}); got != nil || err == nil || errors.Is(err, def.ErrPayload) {
		t.Errorf("an empty answer: %+v, %v; want an error of the row", got, err)
	}
	// 0x7a is the field 15 with a length, which no message has.
	w.reply = append(marshal(t, &ParseReply{Parsed: &Parsed{Signals: []*Signal{alert()}}}), 0x7a, 6, 'g', 'l', 'o', 'b', 'e', 'x')
	got, err := i.Parse(t.Context(), &def.RawGroup{})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(got); strings.Contains(string(b), "globex") {
		t.Errorf("a field that the proto does not have is in what the answer says: %s", b)
	}
}

// An error of the parser that is ErrPayload is that on the other side, with its text. Every other
// one is not, even with its words, nor is a text that cannot cross.
func TestOnlyAnErrorOfThePayloadCrossesAsOne(t *testing.T) {
	w := &wire{}
	kerneltest.Mount(kerneltest.New(t), kernel.Define(kernel.Plugin{ID: "test/holder", Apply: func(c *kernel.Context, _ any) error { w.c = c; return nil }}))
	i := ingest{w, 7, plain()}
	for name, tc := range map[string]struct {
		p    *def.Parsed
		err  error
		want bool
	}{
		"wrapped":         {nil, fmt.Errorf("a list: %w", def.ErrPayload), true},
		"its text alone":  {nil, errors.New(def.ErrPayload.Error()), false},
		"another":         {nil, errors.New("the parser is broken"), false},
		"a status":        {nil, status.Error(codes.Unavailable, "x"), false},
		"no UTF-8":        {&def.Parsed{Signals: []def.Signal{{URL: "\xff"}}}, nil, false},
		"no UTF-8 inside": {&def.Parsed{Signals: []def.Signal{{Labels: map[string]string{"a": "\xff"}}}}, nil, false},
		"nothing at all":  {nil, nil, false},
	} {
		w.target = parser{plain(), func(*def.RawGroup) (*def.Parsed, error) { return tc.p, tc.err }}
		p, err := i.Parse(t.Context(), &def.RawGroup{})
		if p != nil || err == nil || errors.Is(err, def.ErrPayload) != tc.want || tc.err != nil && !strings.Contains(err.Error(), tc.err.Error()) {
			t.Errorf("%s: Parse = %+v, %v; want ErrPayload: %v", name, p, err, tc.want)
		}
	}
}

// A plugin process has the registration alone: no signal, token or map of a tenant.
func TestARemotePluginIsOfferedTheParseHalfAlone(t *testing.T) {
	w := &wire{}
	r := registry{w}
	if err := r.Register(nil, "x", nil); !errors.Is(err, def.ErrRoute) || w.target != nil {
		t.Errorf("Register of nothing = %v, want ErrRoute", err)
	}
	w.reg.Name = "x"
	if got := r.Inventory(); !reflect.DeepEqual(got, []def.Registration{{Name: "x"}}) {
		t.Errorf("Inventory = %+v", got)
	}
	_, get := r.Get(t.Context(), "")
	_, latest := r.Latest(t.Context(), "", "")
	_, group := r.Group(t.Context(), "")
	_, _, create := r.CreateToken(t.Context(), "")
	_, tokens := r.Tokens(t.Context())
	_, last := r.Map(t.Context(), def.Labels, "")
	_, put := r.PutMap(t.Context(), def.Map{})
	for i, err := range []error{get, latest, group, create, tokens, last, put, r.RevokeToken(t.Context(), "")} {
		if !errors.Is(err, remote.ErrNotOffered) {
			t.Errorf("the method %d = %v, want ErrNotOffered", i, err)
		}
	}
}
