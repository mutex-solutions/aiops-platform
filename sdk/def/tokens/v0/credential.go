// SPDX-License-Identifier: Apache-2.0

package tokens

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// bootstrapPrefix begins every bootstrap token: aiops-bt.<tenant>.<secret>.
const bootstrapPrefix = "aiops-bt"

var (
	// tenantID is the format of a tenant id (00-decisions.md section 5.1), which holds no dot.
	tenantID = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,59}[a-z0-9])?$`)
	uuidRE   = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	secretRE = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	nameRE   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

// platform is the reserved id under which a provider keeps what is of no tenant.
const platform = "platform"

func isTenant(id string) bool { return id != platform && tenantID.MatchString(id) }

// NewSecret returns 256 bits of the system's random source in base64url, 43 characters. No path
// lets a caller choose a secret, which is what makes Hash enough (ADR-001 decision 1).
func NewSecret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // it never fails
	return base64.RawURLEncoding.EncodeToString(b)
}

// Hash is the form in which a secret is stored.
func Hash(secret string) [sha256.Size]byte { return sha256.Sum256([]byte(secret)) }

// NewUUID returns a random UUID (RFC 9562, version 4).
func NewUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// NewClientID returns an id for a new agent of the tenant, <tenant>.<uuid>.
func NewClientID(tenant string) string { return tenant + "." + NewUUID() }

// ParseClientID returns the tenant that a client id names, which is unproven, and false for a
// text that is no client id.
func ParseClientID(id string) (tenant string, ok bool) {
	tenant, uuid, _ := strings.Cut(id, ".")
	return tenant, isTenant(tenant) && uuidRE.MatchString(uuid)
}

// BootstrapToken is the text of a bootstrap token of the tenant.
func BootstrapToken(tenant, secret string) string {
	return strings.Join([]string{bootstrapPrefix, tenant, secret}, ".")
}

// ParseBootstrap returns the tenant that a bootstrap token names, which is unproven, and its
// secret, and false for a text that is no bootstrap token.
func ParseBootstrap(raw string) (tenant, secret string, ok bool) {
	p := strings.Split(raw, ".")
	if len(p) != 3 || p[0] != bootstrapPrefix || !isTenant(p[1]) || !secretRE.MatchString(p[2]) {
		return "", "", false
	}
	return p[1], p[2], true
}

const metricsWrite = "metrics:write"

// AgentScopes are the scopes that the token of an agent may have.
func AgentScopes() []string {
	return []string{"fleet", metricsWrite, "logs:write", "traces:write", "profiles:write"}
}

// AdminScope is the scope of an administrator's token.
const AdminScope = "admin"

func readScopes() []string {
	return []string{"metrics:read", "logs:read", "traces:read", "profiles:read", "rules:read", "alerts:read"}
}

// CheckAgentScopes refuses a request for no scope, or for one that is not of AgentScopes.
func CheckAgentScopes(scopes []string) error { return within(scopes, AgentScopes()) }

func within(scopes, allowed []string) error {
	if len(scopes) == 0 {
		return fmt.Errorf("%w: none is named", ErrScope)
	}
	for i, s := range scopes {
		if !slices.Contains(allowed, s) || slices.Contains(scopes[:i], s) {
			return fmt.Errorf("%w: %q", ErrScope, s)
		}
	}
	return nil
}

// Check refuses a spec that no provider takes, and returns the life of the token.
func (s ServiceSpec) Check() (time.Duration, error) {
	if !nameRE.MatchString(s.Name) {
		return 0, fmt.Errorf("%w: the name %q of a service token", ErrInvalid, s.Name)
	}
	if !slices.Equal(s.Scopes, []string{metricsWrite}) {
		if err := within(s.Scopes, readScopes()); err != nil {
			return 0, err
		}
	}
	if s.Life < 0 || s.Life > 0 && s.Life < time.Second {
		return 0, fmt.Errorf("%w: a service token that lives %s", ErrInvalid, s.Life)
	}
	if s.Life == 0 {
		return ServiceLife, nil
	}
	return s.Life, nil
}

// Check refuses a spec that no provider takes.
func (s BootstrapSpec) Check() error {
	switch {
	case s.TTL < time.Second:
		return fmt.Errorf("%w: a bootstrap token that lives %s", ErrInvalid, s.TTL)
	case s.MaxUses < 1 || s.MaxUses > 1_000_000:
		return fmt.Errorf("%w: a bootstrap token with %d uses", ErrInvalid, s.MaxUses)
	case s.CIDR.IsValid() && s.CIDR.Addr().Is4In6():
		return fmt.Errorf("%w: the CIDR %s maps IPv4 into IPv6", ErrInvalid, s.CIDR)
	}
	for name := range s.Attributes { // as the installer (ADR-068 decision 26)
		if name == "" || strings.HasPrefix(name, "collector.") || strings.HasPrefix(name, "host.") {
			return fmt.Errorf("%w: the attribute %q is reported by the agent itself", ErrInvalid, name)
		}
	}
	return nil
}

// Check refuses an agent that is not one of the tenant, or whose kind or pods make no sense.
func (a Agent) Check(tenant string) error {
	of, ok := ParseClientID(a.ID)
	switch {
	case !ok || of != tenant:
		return fmt.Errorf("%w: %q is no agent of the tenant", ErrInvalid, a.ID)
	case a.Kind != Host && a.Kind != Cluster, a.Kind == Host && a.Pods != 0:
		return fmt.Errorf("%w: an agent of the kind %q with %d pods", ErrInvalid, a.Kind, a.Pods)
	}
	return CheckPods(a.Pods)
}

// CheckPods refuses a number of pods that no cluster has.
func CheckPods(n int) error {
	if n < 0 || n > 1_000_000 {
		return fmt.Errorf("%w: %d pods", ErrInvalid, n)
	}
	return nil
}
