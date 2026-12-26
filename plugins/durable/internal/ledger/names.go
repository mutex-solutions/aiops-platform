// SPDX-License-Identifier: Apache-2.0

package ledger

import (
	"errors"
	"fmt"

	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
)

// ErrNameCollision reports a derived name that another plugin id holds (ADR-064
// decision 26).
var ErrNameCollision = errors.New("durable: derived name already held by another plugin id")

// NameRegistry refuses a derived name already held for another plugin id,
// including detached or purged entries (ADR-064 decision 26).
type NameRegistry struct {
	claims map[string]string
}

// NewNameRegistry returns an empty registry.
func NewNameRegistry() *NameRegistry { return &NameRegistry{claims: map[string]string{}} }

// Claim derives and claims the name of pluginID. A second id deriving a claimed
// name is refused with ErrNameCollision naming both ids.
func (r *NameRegistry) Claim(pluginID string) (string, error) {
	name, err := driver.DerivedName(pluginID)
	if err != nil {
		return "", err
	}
	return name, r.hold(name, pluginID)
}

// hold claims a name that the registry holds for pluginID.
func (r *NameRegistry) hold(name, pluginID string) error {
	if prev, ok := r.claims[name]; ok && prev != pluginID {
		return fmt.Errorf("%w: name %q is held by %q, refused for %q", ErrNameCollision, name, prev, pluginID)
	}
	r.claims[name] = pluginID
	return nil
}
