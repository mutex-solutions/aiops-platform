// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"context"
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
)

// Principal is one of the six principals the bootstrap SQL file creates.
type Principal struct {
	Name  string
	Login bool
}

// BootstrapPrincipals lists the six principals of ADR-064 decision 23, in the
// order the bootstrap creates them.
var BootstrapPrincipals = []Principal{
	{Name: PrincipalMigrationOwner, Login: false},
	{Name: PrincipalMigrationLogin, Login: true},
	{Name: PrincipalRoleAdmin, Login: true},
	{Name: PrincipalPlatformRole, Login: false},
	{Name: PrincipalPlatformLogin, Login: true},
	{Name: PrincipalRuntimeLogin, Login: true},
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

// Bootstrap creates the six site principals and database grants in a single
// transaction on a disposable database (ADR-064 decision 23).
func Bootstrap(ctx context.Context, tx pgx.Tx, prefix string) error {
	if err := ValidateRolePrefix(prefix); err != nil {
		return err
	}
	var dbName string
	if err := tx.QueryRow(ctx, "SELECT current_database()").Scan(&dbName); err != nil {
		return fmt.Errorf("driver: read the throwaway database name: %w", err)
	}
	role := func(name string) string {
		r, err := BootstrapRole(prefix, name)
		if err != nil {
			panic(err) // prefix validated above and name is a principal constant
		}
		return pgx.Identifier{r}.Sanitize()
	}
	owner := role(PrincipalMigrationOwner)
	migrationLogin := role(PrincipalMigrationLogin)
	roleAdmin := role(PrincipalRoleAdmin)
	platformRole := role(PrincipalPlatformRole)
	platformLogin := role(PrincipalPlatformLogin)
	runtimeLogin := role(PrincipalRuntimeLogin)
	db := pgx.Identifier{dbName}.Sanitize()
	stmts := []string{
		"CREATE ROLE " + owner + " NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS",
		"CREATE ROLE " + migrationLogin + " LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS",
		"CREATE ROLE " + roleAdmin + " LOGIN NOSUPERUSER NOCREATEDB CREATEROLE NOREPLICATION NOBYPASSRLS",
		"ALTER ROLE " + roleAdmin + " SET createrole_self_grant = ''",
		"CREATE ROLE " + platformRole + " NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS",
		"CREATE ROLE " + platformLogin + " LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS",
		"CREATE ROLE " + runtimeLogin + " LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS",
		"GRANT " + owner + " TO " + migrationLogin + " WITH INHERIT FALSE, SET TRUE, ADMIN FALSE",
		"GRANT " + platformRole + " TO " + platformLogin + " WITH INHERIT FALSE, SET TRUE, ADMIN FALSE",
		"GRANT CREATE ON DATABASE " + db + " TO " + owner,
		"REVOKE CONNECT, TEMPORARY ON DATABASE " + db + " FROM PUBLIC",
		"GRANT CONNECT ON DATABASE " + db + " TO " + migrationLogin + ", " + roleAdmin + ", " + platformLogin + ", " + runtimeLogin,
	}
	for _, st := range stmts {
		if _, err := tx.Exec(ctx, st); err != nil {
			return fmt.Errorf("driver: bootstrap of %s: %w", prefix, err)
		}
	}
	return nil
}
