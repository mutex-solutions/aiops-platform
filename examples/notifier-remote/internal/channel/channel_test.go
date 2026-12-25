// SPDX-License-Identifier: Apache-2.0

package channel_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/mutex-solutions/aiops-platform/examples/notifier-remote/internal/channel"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

type broken struct{ bytes.Buffer }

func (*broken) Write([]byte) (int, error) { return 0, errors.New("the disk is full") }

// Each message is one line that holds all of it, one that is sent again is no second line, and one
// that could not be written is not taken for sent.
func TestAMessageIsOneLine(t *testing.T) {
	var c *kernel.Context
	kerneltest.Mount(kerneltest.New(t), kernel.Define(kernel.Plugin{ID: "test/holds", Apply: func(of *kernel.Context, _ any) error { c = of; return nil }}))
	var out bytes.Buffer
	x := channel.New(c, &out)
	n := notifiers.Notification{Class: notifiers.Incident, Kind: "incident.opened", Target: "ops", DedupeKey: "k1", Title: "title\nof k1", Fields: []notifiers.Field{{Name: "region", Value: "north"}}}
	first, err := x.Send(t.Context(), n)
	again, _ := x.Send(t.Context(), n)
	n.DedupeKey = "k2"
	other, _ := x.Send(t.Context(), n)
	lines := bytes.Split(bytes.TrimSuffix(out.Bytes(), []byte("\n")), []byte("\n"))
	var got notifiers.Notification
	if err != nil || first == "" || again != first || other == first || len(lines) != 2 || json.Unmarshal(lines[1], &got) != nil || got.DedupeKey != "k2" || got.Title != n.Title || got.Fields[0] != n.Fields[0] {
		t.Errorf("the ids %q, %q and %q, %v, and the lines %q", first, again, other, err, lines)
	}
	if id, err := channel.New(c, &broken{}).Send(t.Context(), n); id != "" || err == nil {
		t.Errorf("a line that was not written gives %q, %v", id, err)
	}
}

func TestQuiet(t *testing.T) {
	for _, c := range []struct {
		hour, from, to int
		want           bool
	}{{3, 0, 0, false}, {3, 1, 5, true}, {5, 1, 5, false}, {1, 1, 5, true}, {23, 22, 6, true}, {5, 22, 6, true}, {6, 22, 6, false}, {12, 22, 6, false}} {
		if got := channel.Quiet(c.hour, c.from, c.to); got != c.want {
			t.Errorf("Quiet(%d, %d, %d) = %v", c.hour, c.from, c.to, got)
		}
	}
}
