// SPDX-License-Identifier: Apache-2.0

// Package channel is the notifier of example/notifier-remote: a channel that writes each message as
// one JSON line.
package channel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"slices"
	"sync"

	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// remember is how many messages the channel knows, so that one that is sent again is written once.
// The dispatcher remembers them too, over a restart.
const remember = 4096

// Channel is a notifiers.Notifier.
type Channel struct {
	c    *kernel.Context
	mu   sync.Mutex
	out  io.Writer
	sent []string
}

// New returns the channel of the activation c, which writes to out.
func New(c *kernel.Context, out io.Writer) *Channel { return &Channel{c: c, out: out} }

// Capabilities returns none: no thread, no edit, no button, and no way to one person.
func (*Channel) Capabilities() notifiers.Capabilities { return notifiers.Capabilities{} }

// Send writes n and returns its id, a digest of all that it holds. One instance is for one tenant,
// which no call names, so the key of a message is its id only with the content beside it.
func (x *Channel) Send(ctx context.Context, n notifiers.Notification) (string, error) {
	leave, ok := x.c.Enter()
	if !ok {
		return "", kernel.ErrInactive
	}
	defer leave()
	line, err := json.Marshal(n)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(line)
	id := hex.EncodeToString(sum[:16])
	x.mu.Lock()
	defer x.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if slices.Contains(x.sent, id) {
		return id, nil
	}
	if _, err := x.out.Write(append(line, '\n')); err != nil {
		return "", err
	}
	if x.sent = append(x.sent, id); len(x.sent) > remember {
		x.sent = x.sent[1:]
	}
	return id, nil
}

// Quiet reports whether hour is in the hours from from up to to, over midnight where to is less.
func Quiet(hour, from, to int) bool {
	if from <= to {
		return from <= hour && hour < to
	}
	return hour >= from || hour < to
}
