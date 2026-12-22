// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// ErrPluginID reports an id that is not <owner>/<name> in kebab-case.
var ErrPluginID = errors.New("driver: invalid plugin id")

var kebabRE = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// DerivedName derives the schema name and the name part of the roles of a plugin from its
// id (ADR-064 decision 26). For the owner aiops it is the plugin name with '-' written
// '_'; for any other owner the owner and the name, each so written, joined by "__". A
// name longer than 44 bytes is cut to 33 bytes and gets "_" and the first ten hexadecimal
// digits of the SHA-256 of the id. boot, which may not import this package, holds a copy.
func DerivedName(pluginID string) (string, error) {
	owner, name, _ := strings.Cut(pluginID, "/")
	if len(owner) > 128 || len(name) > 128 || !kebabRE.MatchString(owner) || !kebabRE.MatchString(name) {
		return "", fmt.Errorf("%w: %q is not <owner>/<name> in kebab-case", ErrPluginID, pluginID)
	}
	out := strings.ReplaceAll(name, "-", "_")
	if owner != "aiops" {
		out = strings.ReplaceAll(owner, "-", "_") + "__" + out
	}
	if len(out) > 44 {
		sum := sha256.Sum256([]byte(pluginID))
		out = out[:33] + "_" + hex.EncodeToString(sum[:])[:10]
	}
	return out, nil
}

// PluginRole returns the p role of a plugin id (ADR-064 decision 23).
func PluginRole(prefix, pluginID string) (string, error) {
	return derivedRole(prefix, RoleKindPlugin, pluginID)
}

// MaintenanceRole returns the m role of a plugin id (ADR-064 decision 23).
func MaintenanceRole(prefix, pluginID string) (string, error) {
	return derivedRole(prefix, RoleKindMaintenance, pluginID)
}

func derivedRole(prefix string, kind RoleKind, pluginID string) (string, error) {
	name, err := DerivedName(pluginID)
	if err != nil {
		return "", err
	}
	return RoleName(prefix, kind, name)
}
