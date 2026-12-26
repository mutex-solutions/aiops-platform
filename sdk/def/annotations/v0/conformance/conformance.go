// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the annotations definition (07-c4-plugin-sdk.md section 8.2): what
// is written is shown with its time, its text as text, its canonical tags and its link; a second write
// under one key takes the place of the first; and no tenant shows what another one wrote. The package
// imports the standard library, sdk/kernel, definitions and their fakes only.
package conformance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	annotations "github.com/mutex-solutions/aiops-platform/sdk/def/annotations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Env is the provider under test on its root, with a place for the annotations of the tenants acme and
// globex.
type Env struct {
	Root     *kernel.Root
	Provider *kernel.Fiber
	// Shown returns what the server shows to people of the tenant, the oldest write first.
	Shown func(tenant string) []Shown
	// Away takes the server down, and brings it back.
	Away func(away bool)
}

// Shown is an annotation as a person sees it: Text without the link and with no escape in it.
type Shown struct {
	At, Until time.Time // Until is the zero time for a mark at one time
	Text      string
	Tags      []string
	Link      string
}

// Run runs the suite, each case on a mount of its own.
func Run(t *testing.T, mount func(t *testing.T) *Env) {
	t.Helper()
	start := func(t *testing.T) (*Env, annotations.Annotations, context.Context) {
		e := mount(t)
		if err := e.Root.Settle(t.Context()); err != nil {
			t.Fatal(err)
		}
		deftest.Active(t, e.Provider)
		_, _, v := deftest.Consume(t, e.Root, annotations.Key)
		return e, v, tenantsfake.As(t.Context(), "acme")
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	about := func(t *testing.T) (out []entity.Ref) {
		for _, s := range []string{"service:prod/shop/cart", "workload:eu-1/shop/Deployment/cart"} {
			r, err := entity.Parse(s)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, r)
		}
		return out
	}
	rec := deftest.Ran(t, "annotations", "obligations")
	rec.Run(t, "write", func(t *testing.T) {
		e, v, acme := start(t)
		const text = "The disk <b>is</b> full & \"quoted\"\n[a](https://example.com)"
		for _, a := range []annotations.Annotation{
			{Key: "change:c-1", At: at, Text: text, Tags: []string{"change"}, Entities: about(t), Link: "/d/changes?var-change=c-1&x=<y>"},
			{Key: "resolved:i-1", At: at, Until: at.Add(time.Hour), Text: "over", Link: "https://aiops.example.com/i-1"},
		} {
			before := len(e.Shown("acme"))
			if ref, err := v.Write(acme, a); err != nil || ref == "" {
				t.Fatalf("annotations/write: %q, %v", ref, err)
			}
			got := e.Shown("acme")
			if len(got) != before+1 {
				t.Fatalf("annotations/write: %d annotations are shown, want one more than %d", len(got), before)
			}
			s := got[before]
			if !s.At.Equal(a.At) || !s.Until.Equal(a.Until) || s.Text != a.Text || s.Link != a.Link {
				t.Errorf("annotations/write: %+v is shown as %+v", a, s)
			}
			for _, tag := range a.AllTags() {
				if !slices.Contains(s.Tags, tag) {
					t.Errorf("annotations/write: the tags are %v, without %s", s.Tags, tag)
				}
			}
		}
	})
	rec.Run(t, "many", func(t *testing.T) { // an incident may be on more than a server takes as tags
		e, v, acme := start(t)
		a := annotations.Annotation{Key: "opened:i-1", At: at, Text: "down", Tags: []string{"incident", "id:i-1"}}
		for i := range 60 {
			r, err := entity.Parse(fmt.Sprintf("service:prod/shop/storefront-api-%02d", i))
			if err != nil {
				t.Fatal(err)
			}
			a.Entities = append(a.Entities, r)
		}
		if _, err := v.Write(acme, a); err != nil {
			t.Fatalf("annotations/many: %v", err)
		}
		got := e.Shown("acme")
		if len(got) != 1 || !strings.HasPrefix(got[0].Text, a.Text) {
			t.Fatalf("annotations/many: %+v are shown", got)
		}
		for i, tag := range a.AllTags() {
			if !slices.Contains(got[0].Tags, tag) && (i < len(a.Tags) || !strings.Contains(got[0].Text, tag)) {
				t.Errorf("annotations/many: %s is no tag, and the text does not name it: %+v", tag, got[0])
			}
		}
	})
	rec.Run(t, "again", func(t *testing.T) {
		e, v, acme := start(t)
		a := annotations.Annotation{Key: "change:c-1", At: at, Text: "applied", Tags: []string{"change", "applied"}, Entities: about(t)}
		first, err := v.Write(acme, a)
		if err != nil || first == "" {
			t.Fatalf("annotations/again: the first write is %q, %v", first, err)
		}
		if _, err := v.Write(acme, annotations.Annotation{Key: "change:c-10", At: at, Text: "another one"}); err != nil {
			t.Fatal(err)
		}
		a.Text, a.Tags, a.Until = "applied, and cleared", []string{"change", "cleared"}, at.Add(time.Minute)
		if again, err := v.Write(acme, a); err != nil || again != first {
			t.Errorf("annotations/again: the second write is %q, %v, want %q", again, err, first)
		}
		got := e.Shown("acme")
		if len(got) != 2 {
			t.Fatalf("annotations/again: %d annotations are shown, want one for each key", len(got))
		}
		if s := got[0]; s.Text != a.Text || !s.Until.Equal(a.Until) || !slices.Contains(s.Tags, "cleared") || slices.Contains(s.Tags, "applied") || got[1].Text != "another one" {
			t.Errorf("annotations/again: %+v are shown", got)
		}
		if ref, err := v.Write(acme, a); err != nil || ref != first || len(e.Shown("acme")) != 2 {
			t.Errorf("annotations/again: a repeat is %q, %v, want %q and no new mark", ref, err, first)
		}
	})
	rec.Run(t, "tenants", func(t *testing.T) {
		e, v, acme := start(t)
		globex := tenantsfake.As(t.Context(), "globex")
		for ctx, text := range map[context.Context]string{acme: "of acme", globex: "of globex"} {
			if _, err := v.Write(ctx, annotations.Annotation{Key: "change:c-1", At: at, Text: text}); err != nil {
				t.Fatal(err)
			}
		}
		for tenant, want := range map[string]string{"acme": "of acme", "globex": "of globex"} {
			if got := e.Shown(tenant); len(got) != 1 || got[0].Text != want {
				t.Errorf("annotations/tenants: %s is shown %+v", tenant, got)
			}
		}
	})
	rec.Run(t, "refusals", func(t *testing.T) {
		e, v, acme := start(t)
		a := annotations.Annotation{Key: "change:c-1", At: at, Text: "applied"}
		is := func(what string, ctx context.Context, a annotations.Annotation, want error) {
			t.Helper()
			if ref, err := v.Write(ctx, a); !errors.Is(err, want) || ref != "" {
				t.Errorf("annotations/refusals: %s: %q, %v, want %v", what, ref, err, want)
			}
		}
		is("a call with no handle", t.Context(), a, tenants.ErrNoTenant)
		is("an annotation of no time", acme, annotations.Annotation{Key: "x", Text: "x"}, annotations.ErrInvalid)
		is("a second colon", acme, annotations.Annotation{Key: "change:c:1", At: at, Text: a.Text}, annotations.ErrInvalid)
		for _, tags := range [][]string{{"change", "change:c"}, {"service"}, {"cluster"}, {"key-" + a.Key}, {"key-other"}, {"aiops"}} {
			bad := a
			bad.Tags, bad.Entities = tags, about(t)
			is(fmt.Sprint(tags), acme, bad, annotations.ErrInvalid)
		}
		ended, cancel := context.WithCancel(acme)
		cancel()
		is("a call under an ended context", ended, a, context.Canceled)
		e.Away(true)
		if ref, err := v.Write(acme, a); err == nil || ref != "" || strings.TrimSpace(err.Error()) == "" {
			t.Errorf("annotations/refusals: with the server away: %q, %v", ref, err)
		}
		e.Away(false)
		if got := e.Shown("acme"); len(got) != 0 {
			t.Errorf("annotations/refusals: %+v are shown of the refused", got)
		}
		if _, err := v.Write(acme, a); err != nil || len(e.Shown("acme")) != 1 {
			t.Errorf("annotations/refusals: once the server is back: %v, with %d shown", err, len(e.Shown("acme")))
		}
		deftest.Dispose(t, e.Root, e.Provider)
		is("a call after the provider was disposed", acme, a, kernel.ErrInactive)
	})
}
