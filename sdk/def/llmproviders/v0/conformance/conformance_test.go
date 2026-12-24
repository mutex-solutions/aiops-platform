// SPDX-License-Identifier: Apache-2.0

package conformance_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// sound answers from the exchanges of the suite until its row unloads, and flaw changes it. raw
// has no end of its own.
type sound struct {
	llmproviders.Provider
	raw  llmproviders.Provider
	flaw string
}

func (s sound) Complete(ctx context.Context, req *llmproviders.CompletionRequest) (resp *llmproviders.CompletionResponse, err error) {
	resp, err = s.Provider.Complete(ctx, req)
	if resp != nil && s.flaw == "no usage" {
		resp.Usage = nil
	}
	if resp != nil && s.flaw == "mends arguments" {
		for i := range resp.Message.ToolCalls {
			resp.Message.ToolCalls[i].Arguments = strings.ReplaceAll(resp.Message.ToolCalls[i].Arguments, " ", "")
		}
	}
	return resp, err
}

func (s sound) Stream(ctx context.Context, req *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
	switch s.flaw {
	case "deaf to its context":
		if req.Model == conformance.ModelStalled {
			return errors.New("some error")
		}
	case "deaf to its sink":
		_ = s.Provider.Stream(ctx, req, sink(func(k *llmproviders.Chunk) error { _ = out.Send(k); return nil }))
		return nil
	}
	err := s.Provider.Stream(ctx, req, out)
	if s.flaw == "hides the cut" && err != nil && req.Model == conformance.ModelCut {
		return out.Send(&llmproviders.Chunk{Finish: llmproviders.FinishStop})
	}
	return err
}

func (s sound) Embed(ctx context.Context, req *llmproviders.EmbedRequest) (resp *llmproviders.EmbedResponse, err error) {
	resp, err = s.Provider.Embed(ctx, req)
	if resp != nil && s.flaw == "vectors out of order" {
		slices.Reverse(resp.Vectors)
	}
	var full *llmproviders.Overloaded
	if s.flaw == "overload is any error" && errors.As(err, &full) {
		return nil, errors.New("status 429")
	}
	return resp, err
}

func (s sound) Models(ctx context.Context) (list []llmproviders.Model, err error) {
	if s.flaw == "outlives its row" {
		return s.raw.Models(ctx)
	}
	return s.Provider.Models(ctx)
}

type sink func(*llmproviders.Chunk) error

func (s sink) Send(k *llmproviders.Chunk) error { return s(k) }

func mount(flaw string) conformance.Mount {
	return func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		p := kernel.Define(kernel.Plugin{ID: "test/provider", Inject: []kernel.Dep{kernel.Need(llmproviders.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				from := llmproviders.NewReplay(&llmproviders.Cassette{Interactions: conformance.Exchanges()})
				return llmproviders.Key.Of(c).Register(c, "suite", sound{llmproviders.Bind(c, from), from, flaw})
			}})
		return conformance.Contribution(root.Plugin(p, nil)), root
	}
}

// A provider that keeps the contract passes the obligations half.
func TestObligationsPassOnASoundProvider(t *testing.T) { conformance.Run(t, mount("")) }

// A case more or less is another revision of the suite (ADR-060 decision 10).
func TestSuiteRevision(t *testing.T) {
	src, err := os.ReadFile("../definition.yaml")
	if err != nil {
		t.Fatal(err)
	}
	f, err := deftest.Parse(string(src))
	if err != nil || f.Suite != 1 || len(conformance.Obligations) != 13 || len(conformance.Guards) != 16 {
		t.Errorf("suite revision %d (%v) has %d obligations and %d guard cases; revision 1 is 13 and 16", f.Suite, err, len(conformance.Obligations), len(conformance.Guards))
	}
}

const flawEnv = "LLMPROVIDERS_CONFORMANCE_FLAW"

var failLine = regexp.MustCompile(`(?m)^\s+\S+\.go:\d+: (\S+): `)

// A provider or a dispatcher with one flaw fails the cases of that flaw, with one line each, and
// no other. The suite runs in a child process, whose failure is the point.
func TestAFlawFailsItsCase(t *testing.T) {
	flaws := map[string][]string{
		"no usage":              {"llmproviders/complete", "llmproviders/tool-calls", "llmproviders/conversation", "llmproviders/length"},
		"mends arguments":       {"llmproviders/tool-calls"},
		"deaf to its context":   {"llmproviders/cancel", "llmproviders/release"},
		"deaf to its sink":      {"llmproviders/overload", "llmproviders/refused", "llmproviders/cut", "llmproviders/sink", "llmproviders/cancel", "llmproviders/release"},
		"hides the cut":         {"llmproviders/cut"},
		"vectors out of order":  {"llmproviders/embed"},
		"overload is any error": {"llmproviders/overload"},
		"outlives its row":      {"llmproviders/release"},
		"no scrub":              {"llmproviders/guard-scrub"},
		"no meter":              {"llmproviders/guard-metered"},
		"no pause":              {"llmproviders/guard-paused"},
	}
	if f := os.Getenv(flawEnv); f != "" {
		if !strings.HasPrefix(flaws[f][0], "llmproviders/guard") {
			conformance.Run(t, mount(f))
			return
		}
		conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
			root := kerneltest.New(t)
			rec, p := fake.New()
			w := conformance.Way{Call: rec.Dispatch, Seed: fake.Seed, Metered: rec.Metered, Pause: rec.Pause}
			switch f {
			case "no scrub":
				w.Seed = "Answer in one sentence."
			case "no meter":
				w.Metered = func() []llmproviders.Usage { return nil }
			case "no pause":
				w.Pause = func(bool) {}
			}
			return conformance.Dispatcher(root.Plugin(p, nil), w), root
		})
		return
	}
	for name, want := range flaws {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestAFlawFailsItsCase$", "-test.count=1")
			cmd.Env = append(os.Environ(), flawEnv+"="+name)
			out, err := cmd.CombinedOutput()
			var got []string
			for _, m := range failLine.FindAllStringSubmatch(string(out), -1) {
				got = append(got, m[1])
			}
			if err == nil || !slices.Equal(got, want) {
				t.Errorf("the suite ended with %v and its failure lines name %v, want %v:\n%s", err, got, want, out)
			}
		})
	}
}
