// SPDX-License-Identifier: Apache-2.0

package readtool_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	logsquery "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/readtool"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// mount returns a tool of the operation read, which answers as do does, and its fiber.
func mount(t *testing.T, do func(context.Context, *readtool.Call) (*readtool.Answer, error)) (*readtool.Tool, *kernel.Fiber) {
	t.Helper()
	tool := &readtool.Tool{Bounds: map[string]readtool.Bound{"read": {Window: 3 * time.Hour, Limit: 5}}, Read: do}
	f := kerneltest.New(t).Plugin(kernel.Define(kernel.Plugin{ID: "test/tool", Apply: func(c *kernel.Context, _ any) error { tool.Act = c; return nil }}), nil)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return tool, f
}

func invoke(ctx context.Context, tool *readtool.Tool, args string) (*tools.InvokeResult, error) {
	return tool.Invoke(tenantsfake.As(ctx, "acme"), &tools.InvokeRequest{Args: json.RawMessage(args)})
}

const args = `{"operation":"read","from":"2026-12-23T07:00:00+01:00","to":"2026-12-23T08:00:00.25Z","limit":5}`

// A fault of the call is a refused call, and one of the store a failure of the tool, so a query that
// is wrong closes no breaker and a store that is away is not the model's to mend.
func TestTheKindsOfErrors(t *testing.T) {
	var err error
	tool, _ := mount(t, func(context.Context, *readtool.Call) (*readtool.Answer, error) { return nil, err })
	for _, c := range []struct {
		err  error
		want tools.Status
		text string
	}{
		{readtool.Refuse("at most %d", 5), tools.Refused, "at most 5"},
		{fmt.Errorf("%w: a limit", logsquery.ErrRequest), tools.Refused, "a limit"},
		{fmt.Errorf("%w: line 1", logsquery.ErrQuery), tools.Refused, "line 1"},
		{fmt.Errorf("%w: %w", logsquery.ErrAnswer, logsquery.ErrNumbers), tools.Refused, "counts lines"},
		{fmt.Errorf("%w: maxBytes is 9", logsquery.ErrTooLarge), tools.Refused, "Ask for less"},
		{fmt.Errorf("%w: no secret", logsquery.ErrDenied), tools.Unavailable, "no secret"},
		{logsquery.ErrBusy, tools.Unavailable, "no more queries"},
		{fmt.Errorf("%w: refused", logsquery.ErrUnavailable), tools.Unavailable, "refused"},
		{fmt.Errorf("%w: %w", logsquery.ErrUnavailable, context.DeadlineExceeded), tools.Timeout, "in time"},
		{fmt.Errorf("%w: half", logsquery.ErrAnswer), tools.Failed, "half"},
		{errors.New("a bug"), tools.Failed, "a bug"},
	} {
		err = c.err
		if got := tools.Answer(invoke(t.Context(), tool, args)); got.Status != c.want || !strings.Contains(got.Body, c.text) {
			t.Errorf("%v ends as %s %q, want %s with %q", c.err, got.Status, got.Body, c.want, c.text)
		}
	}
}

// A call that hangs ends with its context and with the row, each by its own error.
func TestACallEndsWithItsContextAndWithTheRow(t *testing.T) {
	entered := make(chan struct{})
	tool, f := mount(t, func(ctx context.Context, _ *readtool.Call) (*readtool.Answer, error) {
		entered <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	})
	ended := make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	call := func() {
		go func() { _, err := invoke(ctx, tool, args); ended <- err }()
		select {
		case <-entered:
		case err := <-ended:
			t.Fatalf("the call did not reach the store: %v", err)
		}
	}
	call()
	cancel()
	if err := <-ended; !errors.Is(err, context.Canceled) {
		t.Errorf("a call whose context ended: %v", err)
	}
	ctx = t.Context()
	call()
	if err := f.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-ended; !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("a call while the row unloads: %v, want ErrInactive", err)
	}
	if _, err := invoke(t.Context(), tool, args); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("a call after the release: %v, want ErrInactive", err)
	}
}

func TestTheFormOfAnAnswer(t *testing.T) {
	found := func(c *readtool.Call, a *readtool.Answer) {}
	tool, _ := mount(t, func(_ context.Context, c *readtool.Call) (*readtool.Answer, error) {
		a := &readtool.Answer{Query: `a "b"`, How: "step 1s"}
		found(c, a)
		return a, nil
	})
	tool.Link = "https://x.example.com/{operation}?q={query}&w={from}-{to}"
	res, err := invoke(t.Context(), tool, args)
	if err != nil {
		t.Fatal(err)
	}
	if want := "read from 2026-12-23T06:00:00Z to 2026-12-23T08:00:00.25Z, step 1s: a \"b\"\nNothing matched.\n"; res.Body != want || len(res.Notes) != 0 {
		t.Errorf("the answer is %q %q, want %q", res.Body, res.Notes, want)
	}
	if r := res.Reference; r.Query != `a "b"` || r.From.UTC().Hour() != 6 || r.To.UTC().Hour() != 8 || r.Link != "https://x.example.com/read?q=a+%22b%22&w=1798005600000-1798012800250" {
		t.Errorf("the reference is %+v", r)
	}
	found = func(c *readtool.Call, a *readtool.Answer) {
		a.List(c, &logsquery.List{Values: []string{"x\ny", strings.Repeat("é", 600)}, AtLimit: true, Warnings: []string{"half"}})
	}
	if res, err = invoke(t.Context(), tool, args); err != nil || !strings.HasSuffix(res.Body, "\nx\\ny\n"+strings.Repeat("é", 512)+"...\n") ||
		strings.Join(res.Notes, "|") != "The answer is at its limit of 5, so the store may have more.|The store says: half" {
		t.Errorf("a list is %q, %q, %v", res.Body, res.Notes, err)
	}
}

func TestLabels(t *testing.T) {
	if got := readtool.Labels(map[string]string{"__name__": "up", "b": "x\"\n", "a": "1"}); got != `up{a="1", b="x\"\n"}` {
		t.Errorf("Labels = %s", got)
	}
	if got := readtool.Labels(nil); got != "{}" {
		t.Errorf("Labels of none = %s", got)
	}
}

func TestNamesThatAProgramChose(t *testing.T) {
	for _, c := range []struct {
		in   map[string]string
		want string
	}{
		{map[string]string{"__name__": "x{}\n  2026-12-25 07:00:00 1\nup", "job": "cart"}, `{"x{}\n  2026-12-25 07:00:00 1\nup", job="cart"}`},
		{map[string]string{"__name__": "http.server.duration", "a b": "v", "c\nd": "w"}, `{"http.server.duration", "a b"="v", "c\nd"="w"}`},
		{map[string]string{"__name__": "job:up:rate5m", "le": "1"}, `job:up:rate5m{le="1"}`},
	} {
		if got := readtool.Labels(c.in); got != c.want {
			t.Errorf("Labels = %s, want %s", got, c.want)
		}
	}
}

func TestLinks(t *testing.T) {
	for l, ok := range map[readtool.Link]bool{"": true, "https://x/{query}?a={from}&b={to}&c={operation}": true, "x/{query}": false, "ftp://x": false,
		"https://x/{tenant}": false, "https://me:pw@x/": false, "https://": false, "https://x/\n": false} {
		if err := l.Check(); (err == nil) != ok {
			t.Errorf("%q: %v", l, err)
		}
	}
}
