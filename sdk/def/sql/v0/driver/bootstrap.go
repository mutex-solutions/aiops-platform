// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"regexp"

	"github.com/jackc/pgx/v5"
)

// Role-name bounds and kinds of ADR-064 decision 23: every database role is
// named by a prefix of at most 15 bytes, a letter of its kind and '_', then a
// name, and the whole role name is at most 61 bytes.  The kinds are p (plugin),
// m (maintenance), w (writer of a definition-owned namespace) and s (bootstrap
// principal).
const (
	MaxRolePrefixBytes = 15
	MaxRoleNameBytes   = 61
)

// RoleKind is the letter that marks the kind of a role (ADR-064 decision 23).
type RoleKind string

const (
	RoleKindPlugin      RoleKind = "p"
	RoleKindMaintenance RoleKind = "m"
	RoleKindWriter      RoleKind = "w"
	RoleKindSystem      RoleKind = "s"
)

// Bootstrap principal fixed names, after prefix + "s_".
const (
	PrincipalMigrationOwner = "migration_owner"
	PrincipalMigrationLogin = "migration_login"
	PrincipalRoleAdmin      = "role_admin"
	PrincipalPlatformRole   = "platform_role"
	PrincipalPlatformLogin  = "platform_login"
	PrincipalRuntimeLogin   = "runtime_login"
	PrincipalReaderLogin    = "reader_login" // of the dashboards, on the views of the plugins alone
)

// Principal is one of the seven principals the bootstrap SQL file creates.
type Principal struct {
	Name  string
	Login bool
}

// BootstrapPrincipals lists the principals of ADR-064 decision 23 and its reader login, in the
// order the bootstrap creates them.
var BootstrapPrincipals = []Principal{
	{Name: PrincipalMigrationOwner, Login: false},
	{Name: PrincipalMigrationLogin, Login: true},
	{Name: PrincipalRoleAdmin, Login: true},
	{Name: PrincipalPlatformRole, Login: false},
	{Name: PrincipalPlatformLogin, Login: true},
	{Name: PrincipalRuntimeLogin, Login: true},
	{Name: PrincipalReaderLogin, Login: true},
}

// Errors of role-name validation.
var (
	ErrRolePrefix = errors.New("driver: invalid role prefix")
	ErrRoleName   = errors.New("driver: invalid role name")
)

var (
	rolePrefixRE = regexp.MustCompile(`^[a-z][a-z0-9]*_$`)
	roleNameRE   = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

// ValidateRolePrefix checks the prefix of ADR-064 decision 23: [a-z][a-z0-9]*_
// and at most 15 bytes.
func ValidateRolePrefix(prefix string) error {
	if len(prefix) < 2 || len(prefix) > MaxRolePrefixBytes || !rolePrefixRE.MatchString(prefix) {
		return fmt.Errorf("%w: must match [a-z][a-z0-9]*_ and be at most %d bytes", ErrRolePrefix, MaxRolePrefixBytes)
	}
	return nil
}

// ValidateRoleKind checks the kind letter of ADR-064 decision 23: p, m, w or s.
func ValidateRoleKind(kind RoleKind) error {
	switch kind {
	case RoleKindPlugin, RoleKindMaintenance, RoleKindWriter, RoleKindSystem:
		return nil
	default:
		return fmt.Errorf("%w: unknown kind %q", ErrRoleName, kind)
	}
}

// RoleName builds prefix + kind + "_" + name and checks the bounds of ADR-064
// decision 23: prefix at most 15 bytes, kind p/m/w/s, name of [a-z][a-z0-9_]*
// and the whole role name at most 61 bytes.
func RoleName(prefix string, kind RoleKind, name string) (string, error) {
	if err := ValidateRolePrefix(prefix); err != nil {
		return "", err
	}
	if err := ValidateRoleKind(kind); err != nil {
		return "", err
	}
	if len(name) == 0 || !roleNameRE.MatchString(name) {
		return "", fmt.Errorf("%w: %q is not a lowercase role name", ErrRoleName, name)
	}
	role := prefix + string(kind) + "_" + name
	if len(role) > MaxRoleNameBytes {
		return "", fmt.Errorf("%w: %q is longer than %d bytes", ErrRoleName, role, MaxRoleNameBytes)
	}
	return role, nil
}

// BootstrapRole returns the bootstrap s role of one fixed principal name.
func BootstrapRole(prefix, name string) (string, error) {
	for _, p := range BootstrapPrincipals {
		if p.Name == name {
			return RoleName(prefix, RoleKindSystem, name)
		}
	}
	return "", fmt.Errorf("%w: %q is not a bootstrap principal", ErrRoleName, name)
}

// RoleNameOfBootstrap is BootstrapRole with the Principal value.
func RoleNameOfBootstrap(prefix string, p Principal) (string, error) {
	return BootstrapRole(prefix, p.Name)
}

// BootstrapSQL is the bootstrap file, the one text that a release ships and that every
// suite, smoke boot and exit runs (ADR-064 decision 23).
//
//go:embed bootstrap.sql
var BootstrapSQL string

// Bootstrap runs BootstrapSQL for the role prefix in tx, on the database of tx, as a
// superuser.
func Bootstrap(ctx context.Context, tx pgx.Tx, prefix string) error {
	if err := ValidateRolePrefix(prefix); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('aiops.bootstrap_role_prefix', $1, true)", prefix); err != nil {
		return fmt.Errorf("driver: bootstrap of %s: %w", prefix, err)
	}
	if _, err := tx.Exec(ctx, BootstrapSQL); err != nil {
		return fmt.Errorf("driver: bootstrap of %s: %w", prefix, err)
	}
	return nil
}
