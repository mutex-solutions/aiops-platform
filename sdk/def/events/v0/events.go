// SPDX-License-Identifier: Apache-2.0

// Package events is the definition of the durable outbox: EmitTx writes an event in
// the caller's sql transaction stamped with its tenant, Subscribe registers a
// handler as an effect, and delivery is at least once (00-decisions.md:216; ADR-064
// decision 12). The outbox itself is data of this definition, Outbox.
package events

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the events key, class P: provider-bound, with an open consumer side.
var Key = kernel.NewKey[Events]("events", 0, kernel.ProviderBound())

// Errors of the events definition.
var (
	// ErrTopicRequired refuses a topic that breaks the rule of CheckTopic.
	ErrTopicRequired = errors.New("events: a topic is required, 1 to 512 bytes of UTF-8 with no control character")
	// ErrTenantRequired is the answer of a provider's reconciler to a call whose context
	// carries no tenant handle.
	ErrTenantRequired = errors.New("events: a tenant handle is required")
	// ErrRule4 names rule 4 of the transaction contract: an event with no tenant needs a
	// transaction of platformSql (ADR-064 decision 8; ADR-065 decision 10).
	ErrRule4       = errors.New("events: EmitTx on a transaction with no tenant (rule 4)")
	ErrInvalidSpec = errors.New("events: invalid event specification")
	// ErrSubscribed reports a second live subscription of one scope to one topic.
	ErrSubscribed = errors.New("events: this scope subscribes to the topic already")
)

// Delivered returns the context that a provider gives to a handler, from one that carries the
// handle under which the outbox keeps the event. The outbox keeps an event of the platform,
// with its order, its subscriptions and its acknowledgements, under tenants.Platform, and that
// handle is taken off: such an event is delivered with none (ADR-065 decisions 3 and 10).
func Delivered(ctx context.Context) context.Context {
	if h, _ := tenants.FromContext(ctx); h.Tenant() == tenants.Platform {
		return tenants.With(ctx, tenants.Handle{})
	}
	return ctx
}

// Event is one durable event. The provider assigns ID and Seq; EmitTx ignores the values
// it is given.
type Event struct {
	ID      string // the same on every redelivery, for an idempotent subscriber
	Seq     int64  // counts from 1 per tenant, and for the platform, in commit order
	Topic   string
	Payload []byte
}

// Handler receives one event. ctx carries the handle of the tenant whose transaction wrote
// it, never one read from the payload, and the zero handle, which is none, for an event of the
// platform. A nil return acknowledges the event for this
// subscription alone. An error or a panic is a failed delivery: the provider delivers the
// event again, under the same ID, and holds the later events of that subscription in that
// tenant until then.
type Handler func(ctx context.Context, event Event) error

const maxTopic = 512 // bytes

// CheckTopic is the rule of a topic, which every provider applies: ErrTopicRequired or nil.
func CheckTopic(topic string) error {
	if topic == "" || len(topic) > maxTopic || !utf8.ValidString(topic) || strings.ContainsFunc(topic, unicode.IsControl) {
		return ErrTopicRequired
	}
	return nil
}

// Events is the outbox view.
type Events interface {
	// EmitTx writes the event in the caller's transaction, so both commit or neither does.
	// In a transaction of platformSql it is an event of the platform, which every subscriber
	// of the topic gets beside those of the tenants. A tx of sql with no tenant is refused
	// with ErrRule4.
	EmitTx(tx sql.Tx, event Event) error
	// Subscribe registers h for the topic as an effect of c. The subscription is keyed by
	// the scope of the caller's row, its tenant and the topic, and outlives c in every
	// tenant, one with no event yet included: a subscriber that comes back gets what it did
	// not acknowledge. A purge of the scope in a tenant ends it there. A live subscriber
	// goes on in the other tenants; one that left then waits only in those that it has a
	// subscription in. A new one starts at the oldest event that the outbox still holds. A
	// second live subscription of one scope to one topic is refused with ErrSubscribed. In the
	// tree of a tenant h is one of that tree and gets the events of its tenant alone.
	Subscribe(c *kernel.Context, topic string, h Handler) error
	// Drained is true only when the outbox holds no event that a subscriber has not
	// acknowledged (ADR-064 decision 29). An event of a topic with no subscriber does not
	// count, and a subscriber that left without a purge does. The function that a provider
	// registers with drained has this meaning too, and answers after the provider quiesced
	// (decision 30), where this method returns kernel.ErrInactive.
	Drained(ctx context.Context) (bool, error)
}
