// SPDX-License-Identifier: Apache-2.0

// Package probe is the test definition marked callback of ADR-063 decision 51, which
// stands in at S2b for the callbacks of ADR-041 decision 13: the key probe, whose one call
// Echo a remote plugin makes as a Callback, and its hooks marked remote, probe/seen,
// of access open, probe/signed, of access signed, and probe/raw, of access open and marked raw, on which a remote plugin listens
// through Listen (ADR-041 decision 14). Its wire form, probe.proto, is beside it, and the
// generated Go of that file, with the plugin half of the definition, is in
// test/remotewire/probe/v0 (ADR-054 decision 56). No shipped distribution links it, and
// its definition.yaml declares suite revision 0, no suite (ADR-060 decisions 28 and 55).
package probe

import (
	"context"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Probe is what the key probe serves.
type Probe interface {
	// Echo is the callback Echo: the answer of the kernel to msg.
	Echo(ctx context.Context, msg string) (string, error)
	// Listen puts fn on the chain of hook, Seen, Signed or Raw, at stage, as an effect of c's
	// fiber.
	Listen(c *kernel.Context, hook *kernel.Event[string], stage string, fn Listener) error
}

// Listener is a listener on a hook of probe: its answer to the msg of a dispatch.
type Listener func(ctx context.Context, msg string) (string, error)

// Key is the key probe at major 0, open to every provider and every consumer, since a
// manifest takes no consumer-bound key (ADR-063 decision 10).
var Key = kernel.NewKey[Probe]("probe", 0)

// SeenStages are the stages of Seen in chain order, which its definition.yaml lists.
var SeenStages = []string{"early", "late"}

// The three hooks of probe, which the provider of Key dispatches.
var (
	Seen   = kernel.NewEvent[string]("probe/seen", kernel.OwnedBy(Key), kernel.Stages(SeenStages...))
	Signed = kernel.NewEvent[string]("probe/signed", kernel.OwnedBy(Key))
	Raw    = kernel.NewEvent[string]("probe/raw", kernel.OwnedBy(Key))
)
