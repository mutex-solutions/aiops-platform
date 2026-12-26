// SPDX-License-Identifier: Apache-2.0

// Package routing is the definition of who gets something: the pillar whose agent has an incident or
// a turn of a chat, and the targets of a notice (00-decisions.md section 4.1; 03-c3-kernel.md section
// 4; 06-c3-chatops-oncall.md sections 1.4 and 5.3). The pillars are those of the committed
// composition: a pillar is the group row "pillar-<id>".
package routing

import (
	"context"
	"errors"
	"fmt"

	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the routing key, class -: open provider and consumer (00-decisions.md section 4.1).
var Key = kernel.NewKey[Routing]("routing", 0)

var (
	// ErrPillar refuses a pillar that somebody asked for and that the composition does not have.
	ErrPillar = errors.New("routing: the pillar is not enabled in this profile")
	// ErrAway reports that nobody can say the targets now: the dispatcher of notifiers is away.
	ErrAway = errors.New("routing: the notifiers are not active")
)

// Ask is what is known of whose agent something is for, the first that counts first. Each is the id of
// a pillar, or "".
type Ask struct {
	Explicit string // that a person named in the request
	Thread   string // of the thread that the turn is in
	Hint     string // of an incident, as its alerts or its finder have it
	Channel  string // that the channel is bound to
	Last     string // that the person last chose in a direct message
	Default  string // of the installation of the chat surface
}

// Source says which part of an Ask won.
type Source string

// The sources.
const (
	Explicit Source = "explicit"
	Thread   Source = "thread"
	Hint     Source = "hint"
	Channel  Source = "channel"
	Last     Source = "last"
	Default  Source = "default" // of the installation, or that of the provider
)

// Route is whose agent something is for.
type Route struct {
	Pillar string
	By     Source
	// Channel is the default channel that the group of the pillar names, "" for none.
	Channel string
}

// Routing is what Key serves, for the tenant of the handle in ctx: with none a call returns
// tenants.ErrNoTenant, and kernel.ErrInactive once the provider is released.
type Routing interface {
	// Pillar returns the first pillar of a that the composition has, and where it has none of them
	// that of the provider's config. Explicit is the exception: one that the composition does not
	// have is ErrPillar, since a person who names a pillar is not handed to another one. A pillar whose
	// rows are not all active is there, and a run of it waits.
	Pillar(ctx context.Context, a Ask) (Route, error)
	// Targets returns the names of the notifiers that receive a notice of the class: each of them gets
	// one. An error says that there may be more than these (notifiers.Registry.Targets), and is ErrAway
	// where the dispatcher of notifiers is away.
	Targets(ctx context.Context, class notifiers.Class) ([]string, error)
}

// Choose is the rule of Routing.Pillar for every provider. fallback is the pillar of its config, which
// may be one that the composition does not have, and has returns the default channel of a pillar and
// whether the composition has it.
func Choose(a Ask, fallback string, has func(id string) (channel string, ok bool)) (Route, error) {
	for _, x := range []Route{{a.Explicit, Explicit, ""}, {a.Thread, Thread, ""}, {a.Hint, Hint, ""}, {a.Channel, Channel, ""}, {a.Last, Last, ""}, {a.Default, Default, ""}} {
		if x.Pillar == "" {
			continue
		}
		channel, ok := has(x.Pillar)
		if ok {
			x.Channel = channel
			return x, nil
		}
		if x.By == Explicit {
			return Route{}, fmt.Errorf("%w: %q", ErrPillar, x.Pillar)
		}
	}
	channel, _ := has(fallback)
	return Route{Pillar: fallback, By: Default, Channel: channel}, nil
}
