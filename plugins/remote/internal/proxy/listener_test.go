// SPDX-License-Identifier: Apache-2.0

package proxy_test

import (
	"context"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/types/known/emptypb"

	aiopsremote "github.com/mutex-solutions/aiops-platform/plugins/remote"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	gates "github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// The remote listeners of the three gates that a third party may listen on (ADR-066 decision 7;
// ADR-041 decisions 14 and 15; 07-c4-plugin-sdk.md section 3.4): the proxy value of the release on
// a manifest that lists the hooks, a scripted instance that reads what crosses as the wire has it,
// and an owner of the gates on the fakes of pii, composition and tenants.

// listening is the kept plugin.yaml of acme/echo with a listener at each of the uses, each
// <hook>@<stage>, and no other thing.
func listening(uses ...string) []byte {
	list := "hooks:\n"
	for _, u := range uses {
		hook, stage, _ := strings.Cut(u, "@")
		list += "  - {hook: " + hook + ", stage: " + stage + "}\n"
	}
	return []byte(strings.Replace(strings.Replace(kept, "registers:\n  - {key: echoers, major: 0}\n", "registers: []\n", 1), "hooks: []\n", list, 1))
}

// row is the row that the proxy value runs as.
const row = "echo:freeze"

type everyRow struct{}

func (everyRow) Enabled(context.Context, string) bool { return true }

// checkOf is the check of a gate for the tenant default within a bound.
type checkOf[A any, V comparable] func(within time.Duration, a A) gates.Decision[V]

// owns mounts an owner of g, which provides key, on w, with rows as the composition.
func owns[A any, V comparable](w *world, key kernel.AnyKey, g *gates.Gate[A, V], rows composition.Reader) checkOf[A, V] {
	w.t.Helper()
	k := bound(w, key, g, rows)
	return func(within time.Duration, a A) gates.Decision[V] { return checks(*k, "default", within, a) }
}

func checks[A any, V comparable](k gates.Checker[A, V], tenant string, within time.Duration, a A) gates.Decision[V] {
	ctx, cancel := context.WithTimeout(tenantsfake.As(context.Background(), tenant), within)
	defer cancel()
	return k.Check(ctx, []kernel.Audience{kernel.Unscoped}, a)
}

// bound mounts the owner of owns and returns its checker.
func bound[A any, V comparable](w *world, key kernel.AnyKey, g *gates.Gate[A, V], rows composition.Reader) *gates.Checker[A, V] {
	w.t.Helper()
	var k gates.Checker[A, V]
	f := w.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/owner-of-" + key.Name(), Provides: []kernel.AnyKey{key},
		Inject: []kernel.Dep{kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
		Apply:  func(c *kernel.Context, _ any) error { k = g.Bind(c, everyRow{}, rows); return nil }}), nil)
	w.want(f, kernel.Active)
	return &k
}

// fields are the values of the fields of a message by their numbers, in the order of the wire.
type fields map[protowire.Number][]string

func fieldsOf(b []byte) fields {
	out := fields{}
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil
		}
		m := protowire.ConsumeFieldValue(num, typ, b[n:])
		if m < 0 {
			return nil
		}
		v := b[n : n+m]
		if typ == protowire.BytesType {
			v, _ = protowire.ConsumeBytes(v)
		} else {
			v = []byte("a number")
		}
		out[num] = append(out[num], string(v))
		b = b[n+m:]
	}
	return out
}

// asked is a call that the kernel made of the instance.
type asked struct {
	method string
	fields fields
}

// listens serves an instance that listens at each of the uses of definition once it is activated,
// and answers each call with what says returns for it, field 1 of the reply. What it was asked is
// in the channel. again plays each session after the first.
func (w *world) listens(definition string, uses []string, says func(ctx context.Context) string, again func(p *peer) error) (*instance, chan asked) {
	calls := make(chan asked, 64)
	refused := make(chan string, 64)
	in := &instance{identify: func(i *remotev0.Identify) { i.Definitions = []string{definition} },
		play: func(n int, p *peer) error {
			if n > 1 && again != nil {
				return again(p)
			}
			p.activate(nil, func() bool {
				for i, u := range uses {
					hook, stage, _ := strings.Cut(u, "@")
					if st := listener(p, definition, hook, stage, uint64(i+1)); st.GetCode() != 0 || st == nil {
						refused <- reason(st) + " " + st.GetMessage()
					}
				}
				return true
			})
			return p.hold()
		},
		other: func(_ any, s grpc.ServerStream) error {
			var in emptypb.Empty
			if err := s.RecvMsg(&in); err != nil {
				return err
			}
			method, _ := grpc.MethodFromServerStream(s)
			calls <- asked{method, fieldsOf(in.ProtoReflect().GetUnknown())}
			var out emptypb.Empty
			if word := says(s.Context()); word != "" {
				out.ProtoReflect().SetUnknown(protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), word))
			}
			return s.SendMsg(&out)
		}}
	w.serve(in, &w.instance, "a1")
	w.t.Cleanup(func() {
		for len(refused) > 0 {
			w.t.Errorf("a listener was refused: %s", <-refused)
		}
	})
	return in, calls
}

// mounted mounts the value of the release on manifest as the row, with it in the committed
// generation as an expected listener of the hooks, one name for each stage.
func (w *world) mounted(manifest []byte, rows *compositionfake.Reader, hooks ...string) *kernel.Fiber {
	w.t.Helper()
	v, err := aiopsremote.Factory(w.timings, nil)(manifest, w.limits(), nil)
	if err != nil {
		w.t.Fatal(err)
	}
	f := w.root.Context().Intercept(composition.Key, composition.RowInfo{ID: row}).Plugin(v, nil)
	w.commits(f, rows, hooks...)
	return f
}

// commits writes the generation of the row with the state of f now.
func (w *world) commits(f *kernel.Fiber, rows *compositionfake.Reader, hooks ...string) {
	rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{{ID: row, Plugin: id, State: w.state(f), Hooks: hooks}}})
}

// gated is a world with the fakes that the listeners and the gates need.
func gated(t testing.TB) (*world, *piifake.Fake, *compositionfake.Reader) {
	t.Helper()
	w := newWorld(t)
	scrub, sp := piifake.New()
	rows, _ := compositionfake.New()
	w.want(w.root.Plugin(sp, nil), kernel.Active)
	return w, scrub, rows
}

// seeded puts each identifier of the fake of pii into a reference, spelled as a reference has it,
// and into a text.
func seeded(t testing.TB) (refs []entity.Ref, text string) {
	t.Helper()
	for _, seed := range slices.Sorted(maps.Keys(piifake.Seeds())) {
		r, err := entity.New(entity.Host, "ext", seed)
		if err != nil {
			t.Fatal(err)
		}
		refs, text = append(refs, r), text+" "+seed
	}
	return refs, text
}

// clean fails the case where an identifier of the fake of pii is in what the instance got, as it
// is or as a reference escapes it, and unless a pseudonym of each kind is.
func (a asked) clean(t testing.TB) {
	t.Helper()
	var all string
	for _, values := range a.fields {
		all += strings.Join(values, "\n") + "\n"
	}
	for seed, kind := range piifake.Seeds() {
		if strings.Contains(all, seed) || strings.Contains(all, url.PathEscape(seed)) {
			t.Errorf("%s: the %s %q crossed: %q", a.method, kind, seed, a.fields)
		}
		if !strings.Contains(all, kind+"-") {
			t.Errorf("%s: no pseudonym of a %s crossed: %q", a.method, kind, a.fields)
		}
	}
}

// What a listener learns is what 07-c4-plugin-sdk.md section 3.4 lists for its hook, every text of
// it scrubbed, in a call of the definition that owns the hook, and its answer is a vote.
func TestAListenerLearnsNoUnscrubbedText(t *testing.T) {
	refs, text := seeded(t)
	digest := [32]byte{1, 2, 3}
	at := time.Date(2026, 12, 24, 10, 0, 0, 5, time.UTC)

	w, scrub, rows := gated(t)
	_, calls := w.listens("approval@0.1", []string{"approval/gates@window", "approval/gates@policy"}, func(context.Context) string { return "raise" }, nil)
	check := owns(w, approval.Key, approval.Gates, rows)
	f := w.mounted(listening("approval/gates@window", "approval/gates@policy"), rows)
	w.want(f, kernel.Active)
	w.commits(f, rows, "approval/gates", "approval/gates")
	d := check(5*time.Second, approval.GateRequest{Digest: digest, ActionClass: "rollout" + text, Targets: refs, Requester: "https://issuer.example.com#" + text, At: at})
	if d.Verdict != approval.Raise || len(d.Votes) != 2 || d.Votes[0].Row != row || d.Votes[0].Err != nil || d.Votes[1].Err != nil {
		t.Fatalf("the check = %+v, want the raise of both stages of %s", d, row)
	}
	got := next(t, calls)
	got.clean(t)
	if got.method != "/aiops.def.approval.v0.Approval/Gates" || got.fields[1][0] != string(digest[:]) || !strings.HasPrefix(got.fields[2][0], "rollout ") ||
		len(got.fields[3]) != len(refs) || !strings.HasPrefix(got.fields[4][0], "https://issuer.example.com#") || len(got.fields[5]) != 1 || len(got.fields) != 5 {
		t.Errorf("the listener was asked %+v", got)
	}
	for _, r := range got.fields[3] {
		if ref, err := entity.Parse(r); err != nil || ref.Kind() != entity.Host {
			t.Errorf("the target %q is no reference of a host: %v", r, err)
		}
	}
	// Where nothing scrubs, nothing leaves, and the check denies.
	next(t, calls)
	scrub.Fail(errors.New("the scrub does not answer"))
	if d := check(5*time.Second, approval.GateRequest{ActionClass: "rollout-restart"}); d.Verdict != approval.Deny || len(calls) != 0 {
		t.Errorf("a check with no scrub = %+v after %d calls, want a deny and none", d, len(calls))
	}

	w, _, rows = gated(t)
	_, calls = w.listens("changes@0.1", []string{"change/pre-dispatch@policy"}, func(context.Context) string { return "allow" }, nil)
	dispatch := owns(w, changes.Key, changes.PreDispatch, rows)
	f = w.mounted(listening("change/pre-dispatch@policy"), rows)
	w.want(f, kernel.Active)
	w.commits(f, rows, "change/pre-dispatch")
	if d := dispatch(5*time.Second, changes.GateRequest{Digest: digest, ActionClass: "rollout" + text, Targets: refs, Requester: text}); d.Verdict != changes.Allow || len(d.Votes) != 1 {
		t.Errorf("the check = %+v, want the allow of the listener", d)
	}
	got = next(t, calls)
	got.clean(t)
	if got.method != "/aiops.def.changes.v0.Changes/PreDispatch" || got.fields[1][0] != string(digest[:]) || len(got.fields[3]) != len(refs) || len(got.fields) != 4 {
		t.Errorf("the listener was asked %+v", got)
	}

	w, _, rows = gated(t)
	_, calls = w.listens("notifiers@0.1", []string{"notify/pre-send@window"}, func(context.Context) string { return "drop" }, nil)
	send := owns(w, notifiers.Key, notifiers.PreSend, rows)
	f = w.mounted(listening("notify/pre-send@window"), rows)
	w.want(f, kernel.Active)
	w.commits(f, rows, "notify/pre-send")
	if d := send(5*time.Second, notifiers.PreSendRequest{Target: "ops" + text, Severity: "P1", IncidentKey: refs[0].String()}); d.Verdict != notifiers.Drop || len(d.Votes) != 1 {
		t.Errorf("the check = %+v, want the drop of the listener", d)
	}
	got = next(t, calls)
	got.clean(t)
	if got.method != "/aiops.def.notifiers.v0.Notifier/PreSend" || !strings.HasPrefix(got.fields[1][0], "ops ") || got.fields[2][0] != "P1" || len(got.fields) != 3 {
		t.Errorf("the listener was asked %+v", got)
	}
}

// One instance serves one tenant, that of its connection (00-decisions.md section 1, principle 6). A
// check for another one reaches nobody and denies, whether the profile says multiTenant or not.
func TestAnInstanceIsNotAskedForAnotherTenant(t *testing.T) {
	w, _, rows := gated(t)
	_, calls := w.listens("approval@0.1", []string{"approval/gates@window"}, func(context.Context) string { return "allow" }, nil)
	k := bound(w, approval.Key, approval.Gates, rows)
	f := w.mounted(listening("approval/gates@window"), rows)
	w.want(f, kernel.Active)
	w.commits(f, rows, "approval/gates")
	for tenant, want := range map[string]approval.Verdict{"default": approval.Allow, "globex": approval.Deny} {
		d := checks(*k, tenant, 5*time.Second, approval.GateRequest{ActionClass: "rollout-restart"})
		if d.Verdict != want || len(d.Votes) != 1 || (d.Votes[0].Err == nil) != (want == approval.Allow) {
			t.Errorf("a check for %s = %+v, want %s", tenant, d, want)
		}
	}
	next(t, calls)
	if len(calls) != 0 {
		t.Errorf("the instance of the tenant default was asked for another one: %+v", next(t, calls))
	}
	w.want(f, kernel.Active)
}

// A listener that hangs denies at the deadline of the check, and so does one that answers no
// verdict (ADR-066 decision 6; ADR-041 decision 15).
func TestAHangingListenerDeniesAtItsDeadline(t *testing.T) {
	w, _, rows := gated(t)
	var word atomic.Pointer[string]
	_, calls := w.listens("approval@0.1", []string{"approval/gates@window"}, func(ctx context.Context) string {
		if s := word.Load(); s != nil {
			return *s
		}
		<-ctx.Done()
		return "allow"
	}, nil)
	check := owns(w, approval.Key, approval.Gates, rows)
	f := w.mounted(listening("approval/gates@window"), rows)
	w.want(f, kernel.Active)
	w.commits(f, rows, "approval/gates")
	began := time.Now()
	d := check(500*time.Millisecond, approval.GateRequest{ActionClass: "rollout-restart"})
	if took := time.Since(began); d.Verdict != approval.Deny || len(d.Votes) != 1 || !errors.Is(d.Votes[0].Err, context.DeadlineExceeded) || took < 500*time.Millisecond || took > 5*time.Second {
		t.Errorf("the check = %+v after %v, want a deny at the deadline", d, took)
	}
	next(t, calls)
	for _, bad := range []string{"", "grant", "ALLOW"} {
		word.Store(&bad)
		if d := check(5*time.Second, approval.GateRequest{}); d.Verdict != approval.Deny || !errors.Is(d.Votes[0].Err, gates.ErrVerdict) {
			t.Errorf("the answer %q gives %+v, want a deny", bad, d)
		}
	}
	ok := "allow"
	word.Store(&ok)
	if d := check(5*time.Second, approval.GateRequest{}); d.Verdict != approval.Allow || len(d.Votes) != 1 {
		t.Errorf("the answer allow gives %+v", d)
	}
	w.want(f, kernel.Active)
}

// A lost session denies: while the proxy dials again, when the instance comes back with one
// listener fewer, and once the row waits for its instance.
func TestALostListenerDenies(t *testing.T) {
	w, _, rows := gated(t)
	uses := []string{"approval/gates@window", "approval/gates@policy"}
	in, _ := w.listens("approval@0.1", uses, func(context.Context) string { return "allow" }, func(p *peer) error {
		p.activate(nil, func() bool { return listener(p, "approval@0.1", "approval/gates", "window", 1).GetCode() == 0 })
		return p.hold()
	})
	check := owns(w, approval.Key, approval.Gates, rows)
	f := w.mounted(listening(uses...), rows)
	w.want(f, kernel.Active)
	w.commits(f, rows, "approval/gates", "approval/gates")
	if d := check(5*time.Second, approval.GateRequest{}); d.Verdict != approval.Allow || len(d.Votes) != 2 {
		t.Fatalf("the check = %+v, want two votes of allow", d)
	}

	in.srv.Stop()
	began := time.Now()
	if d := check(5*time.Second, approval.GateRequest{}); d.Verdict != approval.Deny || time.Since(began) > 4*time.Second {
		t.Errorf("the check after the loss = %+v in %v, want a deny at once", d, time.Since(began))
	}
	until(t, "the row waits for its instance", func() bool { return w.state(f) != kernel.Active })
	w.commits(f, rows, "approval/gates", "approval/gates")
	if d := check(5*time.Second, approval.GateRequest{}); d.Verdict != approval.Deny || len(d.Votes) == 0 || !errors.Is(d.Votes[len(d.Votes)-1].Err, gates.ErrAbsent) {
		t.Errorf("the check with no instance = %+v, want a deny for the absent row", d)
	}

	w.serve(in, &w.instance, "a2")
	if err := w.root.Notify(t.Context(), sidecars.Key); err != nil {
		t.Fatal(err)
	}
	w.want(f, kernel.Active)
	w.commits(f, rows, "approval/gates", "approval/gates")
	if d := check(5*time.Second, approval.GateRequest{}); d.Verdict != approval.Deny || !errors.Is(d.Votes[len(d.Votes)-1].Err, gates.ErrAbsent) {
		t.Errorf("the check with one listener of two = %+v, want a deny", d)
	}
}
