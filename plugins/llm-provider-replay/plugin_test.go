// SPDX-License-Identifier: Apache-2.0

package llmproviderreplay_test

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	llmproviderreplay "github.com/mutex-solutions/aiops-platform/plugins/llm-provider-replay"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

const suite = "testdata/suite.cassette.jsonl"

var update = flag.Bool("update", false, "write the cassette of the suite")

// The cassette of the suite holds its exchanges.
func TestTheCassetteOfTheSuite(t *testing.T) {
	c := llmproviders.Cassette{Interactions: conformance.Exchanges(), Header: llmproviders.CassetteHeader{Cassette: 1, Kind: llmproviders.CassetteKind,
		Note: "Written by hand: the exchanges of the suite of llmProviders; no output of a model is in it."}}
	var want bytes.Buffer
	if err := c.Write(&want); err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := os.WriteFile(suite, want.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := os.ReadFile(suite); err != nil || !bytes.Equal(got, want.Bytes()) {
		t.Errorf("%s does not hold the exchanges of the suite (%v): go test -update writes it", suite, err)
	}
}

// provider mounts the row on the cassettes and returns what it registers.
func provider(t *testing.T, cassettes ...any) llmproviders.Provider {
	t.Helper()
	root := kerneltest.New(t)
	rec, p := fake.New()
	kerneltest.Mount(root, p)
	if err := root.Plugin(llmproviderreplay.Plugin, map[string]any{"cassettes": cassettes}).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	x, ok := rec.Contribution("replay")
	if !ok {
		t.Fatalf("the row registers %v, not replay", rec.Inventory())
	}
	return x
}

// What the row answers is what the file holds: recorded again, it is the same file, byte for byte.
func TestTheRowReplaysByteForByte(t *testing.T) {
	const file = "testdata/transcript.cassette.jsonl"
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	tape, err := llmproviders.ReadCassette(bytes.NewReader(want))
	if err != nil {
		t.Fatal(err)
	}
	rec := llmproviders.NewRecorder(provider(t, file), tape.Header)
	for _, i := range tape.Interactions {
		if err := rec.Stream(t.Context(), i.Completion.Request, &llmproviders.Collector{}); (err != nil) != (i.Error != nil) {
			t.Fatal(err)
		}
	}
	var got bytes.Buffer
	if err := rec.Cassette().Write(&got); err != nil || !bytes.Equal(got.Bytes(), want) {
		t.Errorf("recorded from the row (%v) the cassette is\n%s\nwant\n%s", err, got.Bytes(), want)
	}
}

// A request that no cassette holds fails, and is no refusal of the request that a caller could
// take for an answer of a model server.
func TestADriftedRequestFails(t *testing.T) {
	_, err := provider(t, suite).Complete(t.Context(), &llmproviders.CompletionRequest{Model: conformance.ModelChat, Messages: []llmproviders.Message{{Role: llmproviders.User, Text: "something else"}}})
	var full *llmproviders.Overloaded
	if !errors.Is(err, llmproviders.ErrUnrecorded) || errors.Is(err, llmproviders.ErrRequest) || errors.As(err, &full) || !strings.Contains(err.Error(), "something else") {
		t.Errorf("Complete of a request that drifted = %v, want ErrUnrecorded with the request", err)
	}
}

// The row does not start without a cassette that reads, and says which one does not.
func TestABadCassetteFailsTheRow(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "bad.cassette.jsonl")
	if err := os.WriteFile(bad, []byte(`{"cassette":1,"kind":"llmProviders","upstream":""}`+"\n{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		cassettes []any
		says      string
	}{{nil, "cassettes"}, {[]any{""}, "cassettes"}, {[]any{suite, "testdata/none"}, "cassettes[1], testdata/none"}, {[]any{bad}, "line 2"}} {
		root := kerneltest.New(t)
		_, p := fake.New()
		kerneltest.Mount(root, p)
		if err := root.Plugin(llmproviderreplay.Plugin, map[string]any{"cassettes": c.cassettes}).Await(context.Background()); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("the row on %q = %v, want an error that says %q", c.cassettes, err, c.says)
		}
	}
}
