// SPDX-License-Identifier: Apache-2.0

package fleettemplates

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the fleetTemplates registry, class `-` (open) on both sides, at major 0. It takes no
// contribution from another process (00-decisions.md:239).
var Key = kernel.NewKey[Registry]("fleetTemplates", 0)

// The refusals of the registry. A call on a released registry returns an error that matches
// kernel.ErrInactive.
var (
	// ErrTemplate refuses a registration: its Spec is not valid, or its name or its feature key
	// is taken.
	ErrTemplate = errors.New("fleettemplates: the template is refused")
	// ErrDocument refuses a document of features.
	ErrDocument = errors.New("fleettemplates: the features document is refused")
	// ErrInput refuses an Input that no agent has.
	ErrInput = errors.New("fleettemplates: the input is refused")
	// ErrStale refuses an Input whose Composer is not the Version of the registry now: what is
	// composed would not belong to its key.
	ErrStale = errors.New("fleettemplates: the set of templates has changed")
	// ErrSelfMonitoring reports that no template SelfMonitoring is registered.
	ErrSelfMonitoring = errors.New("fleettemplates: nothing is composed without " + SelfMonitoring)
	// ErrWithheld reports a call of a template that the guard of its row did not make.
	ErrWithheld = errors.New("fleettemplates: the call of the template is withheld")
)

// SelfMonitoring is the name of the template that every composition holds.
const SelfMonitoring = "self-monitoring"

// Tier says which kernel features a host offers (TierOf). A is the highest.
type Tier string

// The three tiers.
const (
	TierA Tier = "A"
	TierB Tier = "B"
	TierC Tier = "C"
)

// Signal names one of the four writers, and the argument by which a template reaches it.
type Signal string

// The writers.
const (
	Metrics  Signal = "metrics"
	Logs     Signal = "logs"
	OTLP     Signal = "otlp"
	Profiles Signal = "profiles"
)

// Spec describes a template. The dispatcher reads it once, at the registration.
type Spec struct {
	// Name is the name of the template, words in lower case joined by "-". Its row is
	// fleet-template-<Name>.
	Name string `json:"name"`
	// Feature is the key of a features document that switches the template; "" for a template
	// that is always on, which has no Fields, no OptIn and no Default.
	Feature string `json:"feature"`
	// Floor is the lowest tier the template runs on: below it, it is left out.
	Floor Tier `json:"floor"`
	// OptIn lets a document ask for the template one tier below Floor too, with the field optIn.
	OptIn bool `json:"optIn"`
	// Default is the value of the field enabled where no document states one.
	Default bool `json:"default"`
	// Fields is the JSON Schema of the fields of the feature beside enabled and optIn: an object
	// with properties and no additional ones, in the keywords that plugin.NewValidator reads. A
	// property with a default always has a value. Nil for none.
	Fields json.RawMessage `json:"fields,omitempty"`
	// Receivers are the writers that the body sends to.
	Receivers []Signal `json:"receivers"`
	// Digest is the digest of the content of the template. It is in Version, so content that
	// changes gives new keys.
	Digest string `json:"digest"`
}

// Values is what a body is made of.
type Values struct {
	// Fields holds each field that has a value, as a literal of the configuration that the
	// dispatcher escaped: a template writes it as it stands, quotes included, and escapes nothing.
	Fields map[string]string
	OS     string
	Arch   string
	Tier   Tier
}

// Template is the contribution.
type Template interface {
	// Body returns the body of the block that the dispatcher declares for the template. In it,
	// argument.<signal>.value is the receiver of each Signal of Spec.Receivers. The body is a
	// function of v alone, holds statements that are complete, and names the host it runs on by
	// the environment of the agent, never by a value. It returns ctx's error when ctx is done.
	Body(ctx context.Context, v Values) (string, error)
}

// Selected is one published revision of a features document.
type Selected struct {
	Revision string   `json:"revision"`
	Document Document `json:"document"` // as Validate returned it
}

// Input is all that a composition depends on. OS is linux or windows; Arch and AgentMinor hold
// lower-case letters, digits, ".", "_" and "-" only.
type Input struct {
	// Pipelines are the revisions selected for the agent. For each feature key the document of
	// the highest priority that states it wins, the first of them on a tie, and its block stands
	// whole: two blocks are never merged.
	Pipelines  []Selected `json:"pipelines"`
	Tier       Tier       `json:"tier"`
	OS         string     `json:"os"`
	Arch       string     `json:"arch"`
	AgentMinor string     `json:"agentMinor"`
	Composer   string     `json:"composer"` // Registry.Version
}

// Key is the composition key: the hex SHA-256 of the canonical encoding of i.
func (i Input) Key() string {
	b, err := json.Marshal(i)
	if err != nil {
		return "" // a document that no JSON text gave, which Compose refuses
	}
	return sum(b)
}

// Output is one served configuration.
type Output struct {
	Content string
	Hash    string // the hex SHA-256 of Content
}

// NewOutput returns content with its hash.
func NewOutput(content string) Output { return Output{Content: content, Hash: sum([]byte(content))} }

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Registry is what Key serves.
type Registry interface {
	// Register adds t under s.Name as an effect of c's fiber, labelled Label(s.Name). It returns
	// an error that matches ErrTemplate, and kernel.ErrInactiveEffect when c's fiber unloads.
	Register(c *kernel.Context, s Spec, t Template) error
	// Compose returns the configuration of in. It holds the four writers, whatever is enabled,
	// each with the client credentials of the agent and the write scopes of its signals, and one
	// block per template that is on: SelfMonitoring and the others with no feature key, and each
	// whose feature is enabled, with the tier at its floor or above. A document that enables a
	// feature whose template has left since is served without it. Nothing that depends on the
	// time is in Content.
	//
	// Each call of a template runs under the guard of its row and of the tenant of ctx
	// (07-c4-plugin-sdk.md section 4.1, M2): a lease on the row's fiber, a deadline, a cap on the
	// calls in flight, and a breaker that opens after calls in a row fail. A template that fails,
	// or that writes a body that does not parse alone, fails the composition: it is never served
	// in part. A call that is not made is ErrWithheld.
	Compose(ctx context.Context, in Input) (Output, error)
	// Validate reads a features document in JSON and returns it with the default of every field
	// that its blocks leave out. It refuses, with ErrDocument, what ParseDocument refuses, a
	// field that the template of a key does not have, and a key with no template registered,
	// unless its block is {"enabled": false}.
	Validate(ctx context.Context, doc []byte) (Document, error)
	// Version is the release of the dispatcher joined with the name and the digest of each Spec
	// registered. It is empty once the registry is released.
	Version(ctx context.Context) string
	// Inventory lists the registered names, sorted; none once the registry is released.
	Inventory() []string
}

// Label is the ledger label of the registration of name.
func Label(name string) string { return "fleetTemplates:" + name }
