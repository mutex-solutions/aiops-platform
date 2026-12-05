// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The fake passes the guard half, as the real dispatcher does.
func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		_, p := fake.New()
		return conformance.Dispatcher(root.Plugin(p, nil)), root
	})
}

type upper struct{}

func (upper) Echo(_ context.Context, msg string) (string, error) { return "up:" + msg, nil }

// The fake records every call and every registered echoer.
func TestRecords(t *testing.T) {
	root := kerneltest.New(t)
	rec, p := fake.New()
	kerneltest.Mount(root, p, kernel.Define(kernel.Plugin{ID: "test/upper", Inject: []kernel.Dep{kernel.Need(echoers.Key)},
		Apply: func(c *kernel.Context, _ any) error { return echoers.Key.Of(c).Register(c, "up", upper{}) }}))
	if r, err := rec.Echo(t.Context(), "up", "hi"); r != "up:hi" || err != nil {
		t.Fatalf("Echo = %q, %v", r, err)
	}
	_, _ = rec.Echo(t.Context(), "nope", "x")
	if got := rec.Calls(); !slices.Equal(got, []fake.Call{{Name: "up", Msg: "hi"}, {Name: "nope", Msg: "x"}}) {
		t.Errorf("Calls = %v", got)
	}
	if x, ok := rec.Contribution("up"); !ok || x != (upper{}) {
		t.Errorf("Contribution(up) = %v, %v", x, ok)
	}
	if _, ok := rec.Contribution("nope"); ok {
		t.Error("Contribution(nope) found an echoer")
	}
}

// boomer is a contribution that panics.
type boomer struct{}

func (boomer) Echo(context.Context, string) (string, error) { panic("boom") }

// A contribution that panics fails its call and no more: the caller of the fake gets an
// error and no panic, and the place of the call is given back, so a row that alternates
// a call that panics and one that answers more often than the cap of 4 allows in flight
// still answers. The panic counts towards the breaker of the row, which three in a row
// open: an open breaker lets a trial through each rest, so the case opens it again until
// a call of the row's other name is withheld.
func TestAPanicOfAContributionIsAFailureOfItsRow(t *testing.T) {
	root := kerneltest.New(t)
	rec, p := fake.New()
	kerneltest.Mount(root, p, kernel.Define(kernel.Plugin{ID: "test/boomer", Inject: []kernel.Dep{kernel.Need(echoers.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			return errors.Join(echoers.Key.Of(c).Register(c, "boom", boomer{}), echoers.Key.Of(c).Register(c, "up", upper{}))
		}}))
	call := func(name string) (r string, err error, panicked any) {
		defer func() { panicked = recover() }()
		r, err = rec.Echo(t.Context(), name, "hi")
		return r, err, nil
	}
	for i := range 10 {
		if r, err, p := call("boom"); p != nil || err == nil || !strings.Contains(err.Error(), "panicked") || !strings.Contains(err.Error(), "boom") {
			t.Fatalf("call %d of boom: Echo = %q, %v, and the caller got the panic %v; want an error that says the contribution panicked", i+1, r, err, p)
		}
		if r, err, _ := call("up"); r != "up:hi" || err != nil {
			t.Fatalf("call %d of up, after as many calls of its row that panicked: Echo = %q, %v; want up:hi: the place of a call that panicked is given back", i+1, r, err)
		}
	}
	for try := 0; ; try++ {
		for range 3 {
			_, _, _ = call("boom")
		}
		if r, err, _ := call("up"); r == "hi" && err == nil {
			break
		} else if try == 20 {
			t.Fatalf("after three calls of its row that panicked Echo(up) = %q, %v, each of %d times; want the fallback hi: a panic counts towards the breaker", r, err, try+1)
		}
	}
}

// The guard of a row is per row, which is the activation of the context that registered
// a name, and every node of it shares the activation (ADR-063 decision 14): a name that
// the row registered through a node that c.Extend returns is withheld while the breaker
// of the row is open. An open breaker lets a trial through each rest, so the case opens
// it again until the call is withheld.
func TestTheGuardOfARowIsItsActivation(t *testing.T) {
	root := kerneltest.New(t)
	rec, p := fake.New()
	kerneltest.Mount(root, p, kernel.Define(kernel.Plugin{ID: "test/row", Inject: []kernel.Dep{kernel.Need(echoers.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			return errors.Join(echoers.Key.Of(c).Register(c, "boom", boomer{}), echoers.Key.Of(c).Register(c.Extend(), "up", upper{}))
		}}))
	for range 20 {
		for range 3 {
			func() {
				defer func() { _ = recover() }()
				_, _ = rec.Echo(t.Context(), "boom", "hi")
			}()
		}
		if r, err := rec.Echo(t.Context(), "up", "hi"); r == "hi" && err == nil {
			return
		}
	}
	t.Errorf("with the breaker of its row open, a name registered through c.Extend() answered each of 20 times; want the fallback hi")
}

// held is a contribution that fails, and with hold says that it was entered and waits for
// hold to close before it answers.
type held struct{ entered, hold chan struct{} }

func (h *held) Echo(context.Context, string) (string, error) {
	if h.hold != nil {
		h.entered <- struct{}{}
		<-h.hold
	}
	return "", errors.New("down")
}

// An open breaker lets one call through as a trial each rest, 100 ms: while the trial is
// in flight a call of the row is withheld with the fallback and never reaches the
// contribution. The rest runs from the admission of the trial, and a call that comes
// later than the rest after it is a trial of its own, so the case measures and tries
// again when the machine was that slow.
func TestAnOpenBreakerLetsOneTrialThroughEachRest(t *testing.T) {
	const rest = 100 * time.Millisecond
	for try := 1; ; try++ {
		root := kerneltest.New(t)
		rec, p := fake.New()
		x := &held{}
		kerneltest.Mount(root, p, kernel.Define(kernel.Plugin{ID: "test/held", Inject: []kernel.Dep{kernel.Need(echoers.Key)},
			Apply: func(c *kernel.Context, _ any) error { return echoers.Key.Of(c).Register(c, "x", x) }}))
		for range 3 {
			if _, err := rec.Echo(t.Context(), "x", "hi"); err == nil {
				t.Fatal("Echo of a failing echoer returned no error")
			}
		}
		time.Sleep(rest)
		x.entered, x.hold = make(chan struct{}), make(chan struct{})
		start := time.Now()
		trial := make(chan struct{})
		go func() {
			defer close(trial)
			_, _ = rec.Echo(t.Context(), "x", "hi")
		}()
		select {
		case <-x.entered:
		case <-trial:
			t.Fatal("after the rest of an open breaker the call was withheld: no trial was let through")
		}
		second := make(chan string, 1)
		go func() {
			r, err := rec.Echo(t.Context(), "x", "hi")
			second <- fmt.Sprint(r, " ", err)
		}()
		var got string
		entered := false
		select {
		case got = <-second:
		case <-x.entered:
			entered = true
		}
		after := time.Since(start)
		close(x.hold)
		<-trial
		if entered {
			got = <-second
		}
		switch {
		case !entered && got == "hi <nil>":
			return
		case !entered || after < rest || try == 20:
			t.Fatalf("a call made %v after the start of the trial, while it was in flight: the echoer was entered %v, and it answered %q; want the fallback hi and no call: an open breaker lets one trial through each rest of %v",
				after, entered, got, rest)
		}
	}
}
