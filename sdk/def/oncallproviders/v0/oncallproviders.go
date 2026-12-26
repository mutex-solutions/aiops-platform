// SPDX-License-Identifier: Apache-2.0

// Package oncallproviders is the registry of the systems that page a person
// (06-c3-chatops-oncall.md section 8; ADR-055 part 2). A provider is a contribution: it has the
// schedules, the contact methods and the escalation. The provider of Key is the dispatcher and the
// only caller of a provider. It asks for one page for each incident, keeps who acknowledged it, and
// answers who is on call from a cache. No hook is on this way, so nothing that a plugin registers can
// withhold a page (00-decisions.md section 2.1 row 5). A tenant with no provider, or with none bound,
// pages nobody, and its incidents say so.
//
// This file has the contribution and the registry, binding.go what a tenant binds, and event.go what
// is told of a page and of the dead-man watch.
package oncallproviders

import (
	"context"
	"errors"
	"fmt"
	"time"
	"unicode"
	"unicode/utf8"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the oncallProviders registry, an open key (00-decisions.md section 4.1).
var Key = kernel.NewKey[Registry]("oncallProviders", 0)

// The refusals of the registry, beside those of tenants.Table for a name, and tenants.ErrNoTenant for
// a call with no handle.
var (
	// ErrProvider refuses a registration of no provider, and an answer of one that is none.
	ErrProvider = errors.New("oncallproviders: there is no provider, or its answer is none")
	// ErrBinding refuses a binding that Check refuses.
	ErrBinding = errors.New("oncallproviders: the binding is not valid")
	// ErrNoProvider and ErrNoPolicy say why nobody is paged.
	ErrNoProvider = errors.New("oncallproviders: no provider is bound")
	ErrNoPolicy   = errors.New("oncallproviders: no policy is bound")
	// ErrNoPage refuses to acknowledge where no page is open.
	ErrNoPage = errors.New("oncallproviders: no page is open for the incident")
	// ErrGone is what a provider returns for a page that it had and has no more, as after a clean-up of its
	// own: nobody is asked for it, and asking again changes nothing. The page of another tenant is another
	// error.
	ErrGone = errors.New("oncallproviders: the provider has the page no more")
	// ErrUnknownPolicy is what a provider returns for a page by a policy that it does not have, and for who is on
	// call by one. It is an answer about the binding, and says nothing against the provider.
	ErrUnknownPolicy = errors.New("oncallproviders: the provider does not have the policy")
	// ErrCaller refuses a request of nobody, or of a caller of another tenant than the handle's.
	ErrCaller = errors.New("oncallproviders: the caller cannot act on the pages of the tenant")
)

// WhoRequest asks who is on call for a policy.
type WhoRequest struct {
	Policy string `json:"policy"` // the provider's own reference
}

// OnCall says who is on call, whoever is asked first at the front. With nobody it is empty.
type OnCall struct {
	Responders []Responder `json:"responders,omitempty"`
}

// Responder is one person. It holds no address: that is the provider's.
type Responder struct {
	Subject string `json:"subject"`        // the platform user, or the provider's own id of the person
	Name    string `json:"name,omitempty"` // for a reader
}

// PageRequest asks for a page. Code builds each field, and none holds a text that a sender or a model
// wrote: what the incident is about is in the incident.
type PageRequest struct {
	IncidentID string `json:"incidentId"` // of which there is one page, however often it is asked for
	Policy     string `json:"policy"`     // the provider's own reference
	Key        string `json:"key"`        // the correlation key of the incident
	Priority   string `json:"priority"`   // P1 to P4
	Title      string `json:"title"`
	URL        string `json:"url,omitempty"` // of the incident, where the site says its public address
}

// PageRef names a page in later calls.
type PageRef struct {
	IncidentID string `json:"incidentId"`
	Ref        string `json:"ref"` // the provider's own id of the page
}

// PageAction is what somebody did about a page.
type PageAction struct {
	// Page has no Ref where the answer that said it was lost: the provider then finds the page of the
	// incident itself.
	Page   PageRef `json:"page"`
	Policy string  `json:"policy,omitempty"` // that the page was asked for by
	By     string  `json:"by,omitempty"`     // the subject who did it, "" for the platform
	Via    string  `json:"via,omitempty"`
}

// PageState is where a page stands with its provider.
type PageState string

// The states.
const (
	PageOpen     PageState = "open"
	PageAcked    PageState = "acked"
	PageResolved PageState = "resolved"
)

// PageStatus is what the provider knows of a page.
type PageStatus struct {
	State PageState `json:"state"`
	By    string    `json:"by,omitempty"` // of PageAcked, as the provider names the person
	// Unanswered says of an open page that the last step passed with no acknowledgement, so the
	// provider asks nobody any more.
	Unanswered bool `json:"unanswered,omitempty"`
}

// Provider is the contribution. Its methods may be called at once. ctx carries the tenant handle. Each
// returns ctx's error once ctx ends, and kernel.ErrInactive once its row is released. No error holds a
// credential or the address of a person.
type Provider interface {
	// WhoIsOnCall says who is on call for the policy now.
	WhoIsOnCall(ctx context.Context, req *WhoRequest) (*OnCall, error)
	// Page starts one page and returns its reference. It is idempotent on the incident id: asked again
	// it pages nobody more and returns the same reference.
	Page(ctx context.Context, req *PageRequest) (*PageRef, error)
	// Ack ends the steps that are left. On a page that is acknowledged or resolved it does nothing, and so
	// does Resolve. With no Ref either is about the one page that the incident may have, and where it has
	// none, as by a policy that the provider does not have, it does nothing and makes none.
	Ack(ctx context.Context, req *PageAction) error
	// Resolve ends the page. On one that is resolved it does nothing.
	Resolve(ctx context.Context, req *PageAction) error
	// Status says where the page stands, also after what somebody did with the provider itself.
	Status(ctx context.Context, ref *PageRef) (*PageStatus, error)
}

// Heartbeater is what a provider may be too: one with an end-to-end monitor of its own, which pages by
// its own policy when no beat comes (ADR-021).
type Heartbeater interface {
	// Heartbeat beats the monitor of the tenant. Where the provider returns a target of its own, the
	// alert router posts the beat straight to it as well.
	Heartbeat(ctx context.Context) (*HeartbeatTarget, error)
}

// HeartbeatTarget is where the alert router reaches the monitor itself. URL is "" for none.
type HeartbeatTarget struct {
	URL string `json:"url,omitempty"`
}

// Registration says where a provider is filed: its tenant, "" for one of process scope, its row and
// its name.
type Registration = tenants.Registration

// Registry is what Key serves. A call but Register and Inventory is for the tenant of the handle in
// ctx. Once the activation of the dispatcher is released every method returns kernel.ErrInactive or
// nothing.
type Registry interface {
	// Register adds p under name as an effect of c's fiber, labelled Label(name). The tenant is that of
	// the tree that c is in. It returns ErrProvider, and tenants.ErrName for an empty or taken name.
	Register(c *kernel.Context, name string, p Provider) error
	// Inventory returns every registration, of every tenant, sorted by name, then tenant.
	Inventory() []Registration

	// Providers returns the names that are registered, ACTIVE and enabled for the tenant, sorted. With
	// none nobody can be paged, and no tool is offered that says who is on call.
	Providers(ctx context.Context) ([]string, error)
	// Bindings returns the bindings of the tenant, sorted by Match.
	Bindings(ctx context.Context) ([]Binding, error)
	// Bind writes b in place of the one of the same Match. It returns ErrBinding, ErrCaller and
	// tenants.ErrUnknown for a provider that is not registered for the tenant.
	Bind(ctx context.Context, by identities.Caller, b Binding) error
	// Unbind drops the binding of match. Without one it does nothing.
	Unbind(ctx context.Context, by identities.Caller, match string) error

	// WhoIsOnCall answers for each binding from the cache, which a job writes once a minute. It never
	// waits for a provider.
	WhoIsOnCall(ctx context.Context) ([]Duty, error)
	// Page pages the incident now, whatever its priority, for a person who asks. It is the one page of
	// the incident, and with a page there it does nothing. It returns ErrNoProvider and ErrNoPolicy.
	Page(ctx context.Context, by identities.Caller, incident string) error
	// Ack acknowledges the open pages of the incident. An acknowledged one stays as it is. It returns
	// ErrNoPage where the incident has no page, or one that is resolved or failed.
	Ack(ctx context.Context, by identities.Caller, via Via, incident string) error
	// Pages returns the pages of the incident, sorted by provider.
	Pages(ctx context.Context, incident string) ([]Page, error)
	// Watch says how the beat of the dead-man watch stands.
	Watch(ctx context.Context) (Watch, error)
}

// Label is the ledger label of the registration of name.
func Label(name string) string { return "oncallProviders:" + name }

// Duty is who is on call by one binding.
type Duty struct {
	Binding Binding `json:"binding"`
	OnCall  OnCall  `json:"onCall"`
	// Known is false where the cache has nothing, or nothing newer than Stale: who is on call is
	// unknown then, and OnCall is what was read at At, if anything was.
	Known bool      `json:"known"`
	At    time.Time `json:"at,omitzero"`
}

const (
	// Refresh is how often the cache of WhoIsOnCall is written, and Stale how old an answer may be:
	// two of them (06-c3-chatops-oncall.md section 8).
	Refresh = time.Minute
	Stale   = 2 * Refresh
	// Reconcile is how often the provider of an open page is asked for its status.
	Reconcile = 30 * time.Second
)

// Via is the way of an acknowledgement.
type Via string

// The ways. ViaProvider is an acknowledgement with the provider itself, which its Status tells of.
const (
	ViaLink     Via = "link"
	ViaAPI      Via = "api"
	ViaChat     Via = "chat"
	ViaProvider Via = "provider"
)

// Status is where a page stands with the dispatcher (06-c3-chatops-oncall.md section 9.3).
type Status string

// The statuses.
const (
	Pending        Status = "pending" // the job is written and the provider has not accepted the page
	Sent           Status = "sent"
	Acked          Status = "acked"
	Unacknowledged Status = "unacknowledged" // nobody answered and nobody is asked any more
	Resolved       Status = "resolved"
	Failed         Status = "failed" // the provider did not accept it in all attempts
)

// Page is the page of an incident with one provider.
type Page struct {
	Incident string `json:"incident"`
	Provider string `json:"provider"`
	Policy   string `json:"policy"`
	Ref      string `json:"ref,omitempty"`
	Status   Status `json:"status"`
	// Attempts counts the calls that ask the provider for the page.
	Attempts int       `json:"attempts"`
	Asked    time.Time `json:"asked"`
	Sent     time.Time `json:"sent,omitzero"`
	AckedBy  string    `json:"ackedBy,omitempty"`
	AckedVia Via       `json:"ackedVia,omitempty"`
}

// Watch is the state of the dead-man watch of a tenant (ADR-021 decisions 3 and 4).
type Watch struct {
	// Beat is the last beat that came, zero for none.
	Beat time.Time `json:"beat,omitzero"`
	// Missed says that no beat came in the timeout.
	Missed bool `json:"missed"`
	// Target is where a bound provider takes the beat itself, "" for nowhere. Whoever writes the
	// configuration of the alert router has it post there too (AlertRouter).
	Target string `json:"target,omitempty"`
}

// maxText bounds each text that a provider returns, in bytes.
const maxText = 1024

func text(s string, empty bool) bool {
	if s == "" {
		return empty
	}
	if len(s) > maxText || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func bad(what string) error { return fmt.Errorf("%w: %s", ErrProvider, what) }

// maxResponders bounds an answer to WhoIsOnCall.
const maxResponders = 100

// Check returns an error that matches ErrProvider for what a dispatcher does not take, or nil.
func (o *OnCall) Check() error {
	if o == nil || len(o.Responders) > maxResponders {
		return bad("who is on call has no list, or one that is too long")
	}
	for _, r := range o.Responders {
		if !text(r.Subject, false) || !text(r.Name, true) {
			return bad("a responder has no subject, or a text that is none")
		}
	}
	return nil
}

// Check is as that of OnCall. of is the incident that was asked for.
func (p *PageRef) Check(of string) error {
	if p == nil || p.IncidentID != of || !text(p.Ref, false) {
		return bad("the reference is not that of the incident")
	}
	return nil
}

// Check is as that of OnCall.
func (s *PageStatus) Check() error {
	if s == nil || s.State != PageOpen && s.State != PageAcked && s.State != PageResolved || s.Unanswered && s.State != PageOpen || !text(s.By, true) {
		return bad("the status is none of the list")
	}
	return nil
}
