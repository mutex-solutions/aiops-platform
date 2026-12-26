// SPDX-License-Identifier: Apache-2.0

// Package tokens is the definition of the token service of a cell (00-decisions.md section 2.1
// row 7 and section 5.4; 04-c3-agent-fleet-gateway.md sections 3.1 and 3.2; ADR-001; ADR-002;
// ADR-068 decisions 2 to 6): the bootstrap tokens and the client secrets of the agents, the
// tokens that the gateway takes, the keys that sign them, and the list of those that end early.
//
//   - Key serves it, provider-bound to aiops/auth, whose keys sign for every tenant, and
//     consumer-bound to the plugins that the distribution manifest lists.
//   - credential.go is the form of the credentials, each of which names its tenant.
//   - lines.go holds the secrets of one agent and the rules by which they come and go
//     (ADR-001 decision 5), and keys.go those of a signing key. Both are pure and are thereby
//     the same for every provider, which brings the store and the lock.
//
// The package imports the standard library, sdk/kernel and the definition of tenants.
package tokens

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the tokens key, class PC (00-decisions.md section 4.1).
var Key = kernel.NewKey[Tokens]("tokens", 0, kernel.ProviderBound(), kernel.ConsumerBound())

// The times that ADR-001 and ADR-002 fix.
const (
	// TTL is the life of the token of an agent, and the longest one of an administrator.
	TTL = 15 * time.Minute
	// Skew is how much longer the gateway takes a token, for a clock that is a little wrong.
	Skew = time.Minute
	// ServiceLife is the life of a service token that names none.
	ServiceLife = 365 * 24 * time.Hour
	// Warn is how long before the end of a service token ExpiringTopic is raised.
	Warn = 30 * 24 * time.Hour
	// MinMargin is the shortest time between the publication of a key and its first signature:
	// so long a connection of a listener that was replaced may live (ADR-068 decision 12).
	MinMargin = 300 * time.Second
)

// MaxDenied is how many tokens Denylist has at most: the gateway takes them in one file of a mebibyte
// with its keys, and past it neither a revocation nor a new key would reach it (ADR-002 decision 3).
const MaxDenied = 6000

// Audience is the aud of every token.
const Audience = "gateway"

// The types of the tokens, in the typ of the JOSE header (ADR-066, the addition on P03).
const (
	AgentType   = "aiops-agent+jwt"
	ServiceType = "aiops-service+jwt"
	AdminType   = "aiops-admin+jwt"
)

// The topics of the events. The payload of each is JSON.
const (
	// DenylistTopic says that Denylist has changed. It is an event of the platform.
	DenylistTopic = "auth.denylist_changed"
	// ExpiringTopic names a service token that ends within Warn, once.
	ExpiringTopic = "service_token.expiring"
	// OverBudgetTopic names an agent that asks for more tokens than its budget, once in a TTL.
	OverBudgetTopic = "agent_client.over_budget"
)

// The refusals. No error holds a secret or a token.
var (
	// ErrRefused refuses a credential: an unknown tenant, an unknown id, a wrong or retired
	// secret and an expired token, which are one answer, and what the next two say.
	ErrRefused = errors.New("tokens: the credential is refused")
	// ErrRevoked refuses the secret of an agent that was revoked, and a denied token.
	ErrRevoked = fmt.Errorf("%w: it is revoked", ErrRefused)
	// ErrSuspended refuses a credential of a tenant that is not active.
	ErrSuspended = fmt.Errorf("%w: the tenant is not active", ErrRefused)
	// ErrAddress refuses a bootstrap token from an address outside its CIDR.
	ErrAddress = errors.New("tokens: the address is outside those of the token")
	// ErrSpent refuses a bootstrap token with no use left.
	ErrSpent = errors.New("tokens: the token has no use left")
	// ErrRotating refuses a rotation while both secrets of the line are in use: a RotatingError.
	ErrRotating = errors.New("tokens: a rotation is under way")
	// ErrTwoLines refuses a secret for an agent that two machines already share: the match does
	// not hold, and the caller creates a new agent (ADR-001 decision 5; ADR-068 decision 5).
	ErrTwoLines = errors.New("tokens: two machines hold this agent id")
	// ErrScope refuses a scope that the token may not have, and a request for none.
	ErrScope = errors.New("tokens: the scope is refused")
	// ErrNoKey reports that no key may sign now.
	ErrNoKey = errors.New("tokens: no signing key is published")
	// ErrRole refuses the administrator's token and key to a process that is no worker.
	ErrRole = errors.New("tokens: the admin key is of the worker role alone")
	// ErrNotFound reports an id that the tenant, or the cell, does not hold.
	ErrNotFound = errors.New("tokens: not found")
	// ErrInvalid refuses an argument.
	ErrInvalid = errors.New("tokens: invalid call")
	// ErrDenylistFull refuses one more revocation of a service token.
	ErrDenylistFull = errors.New("tokens: the denylist of the gateway is full, and the token is not revoked: an entry leaves when its token would have ended, and to drop a signing key ends every token that it signed")
)

// RotatingError is ErrRotating with the time after which the call may succeed.
type RotatingError struct{ RetryAfter time.Duration }

func (e *RotatingError) Error() string        { return ErrRotating.Error() }
func (e *RotatingError) Is(target error) bool { return target == ErrRotating }

// Kind says what holds the secret of an agent.
type Kind string

// The kinds of an enrolment.
const (
	Host    Kind = "host"
	Cluster Kind = "cluster"
)

// BootstrapSpec asks for a bootstrap token of the tenant of the handle in the context.
type BootstrapSpec struct {
	TTL     time.Duration
	MaxUses int
	// CIDR is where the token may be used from, the zero Prefix for anywhere.
	CIDR netip.Prefix
	// Attributes are the default attributes of an agent that enrols with the token.
	Attributes map[string]string
}

// Bootstrap is a bootstrap token without its secret.
type Bootstrap struct {
	ID         string
	Expires    time.Time
	MaxUses    int
	Uses       int
	CIDR       netip.Prefix
	Attributes map[string]string
}

// Grant is a bootstrap token that CheckBootstrap took. Issue checks it again.
type Grant struct {
	Tenant, ID string
	Attributes map[string]string
}

// Agent is who a secret is issued for. ID is a client id (NewClientID) of the tenant of the
// grant. Pods is the number of the collector pods of a cluster, which share the secret.
type Agent struct {
	ID   string
	Kind Kind
	Pods int
}

// ServiceSpec asks for a service token of the tenant of the handle in the context.
type ServiceSpec struct {
	// Name is the subject of the token: lower-case letters, digits and dashes.
	Name string
	// Scopes are read scopes, or metrics:write alone (00-decisions.md section 5.4).
	Scopes []string
	// Life is how long the token lives, ServiceLife for 0.
	Life time.Duration
}

// Service is a service token without its text. ID is its jti.
type Service struct {
	ID      string
	Expires time.Time
}

// Claims are those of a token that Verify took.
type Claims struct {
	Type    string // AgentType, ServiceType or AdminType
	Issuer  string
	Tenant  string // "" for a token of an administrator that names none
	Subject string // the agent id, or the name of the service
	Scopes  []string
	ID      string
	Expires time.Time
}

// Tokens is what Key serves. A call with no other word on it is for the tenant of the handle in
// ctx and refuses a ctx with none (tenants.ErrNoTenant). A call that takes a credential reads
// the tenant from it, whatever handle ctx has, and answers for no other: the hash of the secret
// proves the claim (ADR-068 decision 2). A secret and a token are in the answer of one call and
// nowhere else. Every method may wait for connections to the database, so no caller has one open
// in a transaction of its own (sql.DB). Once the provider is released every method returns
// kernel.ErrInactive.
type Tokens interface {
	// CreateBootstrap makes a bootstrap token and returns its text, once.
	CreateBootstrap(ctx context.Context, spec BootstrapSpec) (Bootstrap, string, error)
	// RevokeBootstrap ends a bootstrap token. The secrets that it gave stay.
	RevokeBootstrap(ctx context.Context, id string) error
	// CheckBootstrap checks a bootstrap token that came from the address from, and counts no
	// use. The refusals are ErrRefused, ErrAddress and ErrSpent.
	CheckBootstrap(ctx context.Context, raw string, from netip.Addr) (Grant, error)
	// Issue gives the agent a secret in a line of its own (Client.Open) and counts one use of
	// the token, both or neither. The refusals are those of CheckBootstrap, ErrRevoked for an
	// agent that was revoked, and ErrTwoLines.
	Issue(ctx context.Context, grant Grant, agent Agent) (secret string, err error)

	// CheckClient checks the credential of an agent, and is no use of it.
	CheckClient(ctx context.Context, clientID, secret string) error
	// Reissue gives the holder of secret a new one in its line (Client.Rotate). pods is as in
	// Agent, and 0 keeps the number. The refusals are ErrRefused and ErrRotating.
	Reissue(ctx context.Context, clientID, secret string, pods int) (string, error)
	// Token returns a token of the agent with the scopes, each of AgentScopes, that lives TTL.
	// An agent over its budget gets it, and OverBudgetTopic is raised.
	Token(ctx context.Context, clientID, secret string, scopes []string) (string, error)

	// Client returns the agent with its lines, whose hashes are zero.
	Client(ctx context.Context, id string) (Client, error)
	// SetPods sets the number of the pods of a cluster.
	SetPods(ctx context.Context, id string, pods int) error
	// Retire ends one line of the agent, or the older of the two secrets of the line.
	Retire(ctx context.Context, id string, line int, older bool) error
	// Revoke ends the agent: every secret of it, and each that would be issued for its id. A
	// token that it holds lives to its end (ADR-002).
	Revoke(ctx context.Context, id string) error

	// MintService makes a service token and returns its text, once.
	MintService(ctx context.Context, spec ServiceSpec) (Service, string, error)
	// RevokeService puts the token on the denylist until it would have ended. ErrDenylistFull is
	// for one more than MaxDenied, of all tenants, and the token then goes on.
	RevokeService(ctx context.Context, id string) error
	// MintAdmin returns a token of the admin issuer that lives ttl, TTL at most, on the worker
	// role alone. It names the tenant of the handle in ctx, and none without one.
	MintAdmin(ctx context.Context, ttl time.Duration) (string, error)

	// Verify checks a token for the audience: its signature, its issuer, its type and its end,
	// and for a service token the denylist and the status of the tenant. An agent's token needs
	// no store that answers. Every refusal is ErrRefused.
	Verify(ctx context.Context, raw, audience string) (Claims, error)
	// Issuers returns the iss of the tokens for the edge, and that of the administrators'.
	Issuers() (edge, admin string)
	// JWKS returns the public keys of the edge issuer, and AdminJWKS those of the other
	// (RFC 7517), as they are now: next, current and previous, and each that a service token
	// needs. They read no tenant.
	JWKS(ctx context.Context) ([]byte, error)
	AdminJWKS(ctx context.Context) ([]byte, error)
	// Denylist returns the jti of every denied token of every tenant that has not ended,
	// sorted. It reads no tenant.
	Denylist(ctx context.Context) ([]string, error)
	// Keys is for the rotation, aiops/auth-keys.
	Keys() Keys
}

// Keys is the life of the signing keys (04-c3-agent-fleet-gateway.md section 3.2 keys). A key
// of the purpose Admins is made and signs on the worker role alone (ErrRole).
type Keys interface {
	// List returns the keys, newest first.
	List(ctx context.Context) ([]SigningKey, error)
	// Next returns the key of the purpose that is not published, and makes it where there is none.
	Next(ctx context.Context, p Purpose) (kid string, err error)
	// Rendered notes that the gateway was asked for a render with the key.
	Rendered(ctx context.Context, kid string) error
	// Publish says that every ready replica of the gateway serves the key. The key signs from
	// margin on, MinMargin at least, and the one before it ends TTL and Skew later. A key that
	// was not rendered is ErrInvalid. A second call changes nothing.
	Publish(ctx context.Context, kid string, margin time.Duration) error
	// Retire deletes each key that has ended and returns their ids.
	Retire(ctx context.Context) ([]string, error)
	// Drop deletes a key now, and with it every token that it signed. The one before it, where
	// the gateway still has it, signs again (DropKey).
	Drop(ctx context.Context, kid string) error
}
