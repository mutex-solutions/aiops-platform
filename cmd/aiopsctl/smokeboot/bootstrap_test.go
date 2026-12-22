// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// TestBootstrapOnDSN exercises the bootstrap of the site roles against a throwaway
// database and checks the six principals, their attributes, memberships and database
// grants (ADR-064 decision 23). It runs where AIOPS_TEST_DSN is set; without the
// test store it skips naming the variable.
func TestBootstrapOnDSN(t *testing.T) {
	dsn := os.Getenv("AIOPS_TEST_DSN")
	if strings.TrimSpace(dsn) == "" {
		t.Skip("AIOPS_TEST_DSN is unset; set it to run the PostgreSQL bootstrap integration case (embedded engine is S3 group 5)")
	}
	ctx := t.Context()
	db, err := sqlfake.Open(ctx, sqlfake.WithEnv(func(string) string { return dsn }))
	if err != nil {
		t.Fatalf("open the throwaway database: %v", err)
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := db.Close(cctx); err != nil {
			t.Errorf("close the throwaway database: %v", err)
		}
	}()
	if err := ApplyBootstrap(ctx, db.DSN, db.RolePrefix); err != nil {
		t.Fatalf("ApplyBootstrap: %v", err)
	}
	conn, err := pgx.Connect(ctx, db.DSN)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	role := func(name string) string {
		r, err := driver.BootstrapRole(db.RolePrefix, name)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	type attrs struct {
		login, createrole, bypassrls bool
		config                       []string
	}
	read := func(name string) attrs {
		var a attrs
		err := conn.QueryRow(ctx, `SELECT rolcanlogin, rolcreaterole, rolbypassrls, rolconfig FROM pg_roles WHERE rolname = $1`, role(name)).Scan(&a.login, &a.createrole, &a.bypassrls, &a.config)
		if err != nil {
			t.Fatalf("role %s: %v", name, err)
		}
		return a
	}
	for _, p := range driver.BootstrapPrincipals {
		a := read(p.Name)
		if a.login != p.Login || a.bypassrls {
			t.Errorf("%s login=%v bypassrls=%v; want login=%v bypassrls=false", p.Name, a.login, a.bypassrls, p.Login)
		}
		wantCreate := p.Name == driver.PrincipalRoleAdmin
		if a.createrole != wantCreate {
			t.Errorf("%s createrole=%v; want %v", p.Name, a.createrole, wantCreate)
		}
	}
	admin := read(driver.PrincipalRoleAdmin)
	if len(admin.config) == 0 || !strings.Contains(strings.Join(admin.config, ","), "createrole_self_grant") {
		t.Errorf("role-admin rolconfig = %v; want createrole_self_grant empty", admin.config)
	}
	member := func(memberName, roleName string) (admin, inherit, set, ok bool) {
		err := conn.QueryRow(ctx, `SELECT m.admin_option, m.inherit_option, m.set_option
			FROM pg_auth_members m
			JOIN pg_roles r ON r.oid = m.roleid
			JOIN pg_roles u ON u.oid = m.member
			WHERE r.rolname = $1 AND u.rolname = $2`, role(roleName), role(memberName)).Scan(&admin, &inherit, &set)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, false, false, false
		}
		if err != nil {
			t.Fatalf("membership %s in %s: %v", memberName, roleName, err)
		}
		return admin, inherit, set, true
	}
	if a, i, s, ok := member(driver.PrincipalMigrationLogin, driver.PrincipalMigrationOwner); !ok || a || i || !s {
		t.Errorf("migration login membership owner: admin=%v inherit=%v set=%v ok=%v; want set-only", a, i, s, ok)
	}
	if a, i, s, ok := member(driver.PrincipalPlatformLogin, driver.PrincipalPlatformRole); !ok || a || i || !s {
		t.Errorf("platform login membership platform role: admin=%v inherit=%v set=%v ok=%v; want set-only", a, i, s, ok)
	}
	for _, m := range []string{driver.PrincipalRuntimeLogin, driver.PrincipalRoleAdmin} {
		for _, r := range []string{driver.PrincipalMigrationOwner, driver.PrincipalPlatformRole} {
			if _, _, _, ok := member(m, r); ok {
				t.Errorf("%s is a member of %s; forbidden", m, r)
			}
		}
	}
	if _, _, _, ok := member(driver.PrincipalPlatformLogin, driver.PrincipalMigrationOwner); ok {
		t.Error("platform login is a member of the migration owner; forbidden")
	}
	var publicGrant, ownerCreate bool
	err = conn.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM pg_database d, aclexplode(d.datacl) a
		WHERE d.datname = current_database() AND a.grantee = 0 AND a.privilege_type IN ('CONNECT','TEMPORARY')
	)`).Scan(&publicGrant)
	if err != nil {
		t.Fatal(err)
	}
	if publicGrant {
		t.Error("PUBLIC retains CONNECT or TEMPORARY on the site database")
	}
	if err := conn.QueryRow(ctx, `SELECT has_database_privilege($1, current_database(), 'CREATE')`, role(driver.PrincipalMigrationOwner)).Scan(&ownerCreate); err != nil || !ownerCreate {
		t.Errorf("migration owner CREATE on database = %v, %v; want true", ownerCreate, err)
	}
	for _, p := range []string{driver.PrincipalMigrationLogin, driver.PrincipalRoleAdmin, driver.PrincipalPlatformLogin, driver.PrincipalRuntimeLogin} {
		var can bool
		if err := conn.QueryRow(ctx, `SELECT has_database_privilege($1, current_database(), 'CONNECT')`, role(p)).Scan(&can); err != nil || !can {
			t.Errorf("%s CONNECT = %v, %v; want true", p, can, err)
		}
	}
	var platformConnect bool
	if err := conn.QueryRow(ctx, `SELECT has_database_privilege($1, current_database(), 'CONNECT')`, role(driver.PrincipalPlatformRole)).Scan(&platformConnect); err != nil {
		t.Fatal(err)
	}
	if platformConnect {
		t.Error("platform role holds CONNECT; the bootstrap grants CONNECT to the four logins only")
	}
	runtimeDSN, err := BootstrapDSN(db.DSN, db.RolePrefix, driver.PrincipalRuntimeLogin)
	if err != nil {
		t.Fatal(err)
	}
	runtimeConn, err := pgx.Connect(ctx, runtimeDSN)
	if err != nil {
		t.Fatalf("connect as runtime login: %v", err)
	}
	defer runtimeConn.Close(ctx)
	for _, target := range []string{driver.PrincipalMigrationOwner, driver.PrincipalPlatformRole} {
		_, err := runtimeConn.Exec(ctx, "SET ROLE "+pgx.Identifier{role(target)}.Sanitize())
		if err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("runtime login SET ROLE %s = %v; want permission denied", target, err)
		}
	}
}

// TestBootstrapTwoDBConnectIsolationOnDSN proves that a runtime login bootstrapped on
// one database cannot connect to another database on the same server (ADR-064
// decision 23): PUBLIC CONNECT is revoked and only the four logins of each database
// receive CONNECT on that database.
func TestBootstrapTwoDBConnectIsolationOnDSN(t *testing.T) {
	dsn := os.Getenv("AIOPS_TEST_DSN")
	if strings.TrimSpace(dsn) == "" {
		t.Skip("AIOPS_TEST_DSN is unset; set it to run the PostgreSQL two-database CONNECT isolation case (embedded engine is S3 group 5)")
	}
	ctx := t.Context()
	a, err := sqlfake.Open(ctx, sqlfake.WithEnv(func(string) string { return dsn }))
	if err != nil {
		t.Fatalf("open database A: %v", err)
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := a.Close(cctx); err != nil {
			t.Errorf("close database A: %v", err)
		}
	}()
	b, err := sqlfake.Open(ctx, sqlfake.WithEnv(func(string) string { return dsn }))
	if err != nil {
		t.Fatalf("open database B: %v", err)
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := b.Close(cctx); err != nil {
			t.Errorf("close database B: %v", err)
		}
	}()
	for _, x := range []*sqlfake.Bundle{a, b} {
		if err := ApplyBootstrap(ctx, x.DSN, x.RolePrefix); err != nil {
			t.Fatalf("ApplyBootstrap on %s: %v", x.Database, err)
		}
	}
	runtimeA, err := driver.BootstrapRole(a.RolePrefix, driver.PrincipalRuntimeLogin)
	if err != nil {
		t.Fatal(err)
	}
	asUser := func(dsn, user string) string {
		u, err := url.Parse(dsn)
		if err != nil {
			t.Fatal(err)
		}
		u.User = url.User(user)
		return u.String()
	}
	conn, err := pgx.Connect(ctx, asUser(a.DSN, runtimeA))
	if err != nil {
		t.Fatalf("runtime login of A cannot connect to its own database: %v", err)
	}
	var one int
	if err := conn.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil || one != 1 {
		t.Fatalf("query on A = %d, %v", one, err)
	}
	_ = conn.Close(ctx)
	if conn, err := pgx.Connect(ctx, asUser(b.DSN, runtimeA)); err == nil {
		_ = conn.Close(ctx)
		t.Fatal("runtime login of A connected to database B; CONNECT isolation failed")
	}
}

func TestBootstrapDSNSwitchesUserAndKeepsTarget(t *testing.T) {
	const dsn = "postgres://postgres@127.0.0.1:54321/aiops_sqlfake_0123456789abcdef?sslmode=disable"
	for _, p := range driver.BootstrapPrincipals {
		got, err := BootstrapDSN(dsn, "sf0123456789ab_", p.Name)
		if err != nil {
			t.Fatalf("BootstrapDSN(%s): %v", p.Name, err)
		}
		want, err := driver.BootstrapRole("sf0123456789ab_", p.Name)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(got)
		if err != nil || u.User == nil || u.User.Username() != want || u.Host != "127.0.0.1:54321" ||
			u.Path != "/aiops_sqlfake_0123456789abcdef" || u.Query().Get("sslmode") != "disable" {
			t.Errorf("BootstrapDSN(%s) = %q (%v)", p.Name, got, err)
		}
	}
	if _, err := BootstrapDSN("not a dsn", "sf0123456789ab_", driver.PrincipalRuntimeLogin); err == nil {
		t.Error("BootstrapDSN accepted an invalid DSN")
	}
	if _, err := BootstrapDSN(dsn, "Bad!", driver.PrincipalRuntimeLogin); err == nil {
		t.Error("BootstrapDSN accepted an invalid role prefix")
	}
}

// TestBootstrapRoleSwitchingOnDSN proves the SET-only role memberships of the
// bootstrap on a real server: the runtime login and role-admin login cannot SET ROLE
// to the migration owner or platform role, while the migration login can take its
// owner and the platform login its platform role.
func TestBootstrapRoleSwitchingOnDSN(t *testing.T) {
	dsn := os.Getenv("AIOPS_TEST_DSN")
	if strings.TrimSpace(dsn) == "" {
		t.Skip("AIOPS_TEST_DSN is unset; set it to run the PostgreSQL role switching case (embedded engine is S3 group 5)")
	}
	ctx := t.Context()
	db, err := sqlfake.Open(ctx, sqlfake.WithEnv(func(string) string { return dsn }))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := db.Close(cctx); err != nil {
			t.Errorf("close database: %v", err)
		}
	}()
	if err := ApplyBootstrap(ctx, db.DSN, db.RolePrefix); err != nil {
		t.Fatalf("ApplyBootstrap: %v", err)
	}
	as := func(principal string) (*pgx.Conn, string) {
		role, err := driver.BootstrapRole(db.RolePrefix, principal)
		if err != nil {
			t.Fatal(err)
		}
		login, err := BootstrapDSN(db.DSN, db.RolePrefix, principal)
		if err != nil {
			t.Fatal(err)
		}
		conn, err := pgx.Connect(ctx, login)
		if err != nil {
			t.Fatalf("connect as %s: %v", role, err)
		}
		t.Cleanup(func() { _ = conn.Close(context.Background()) })
		var current string
		if err := conn.QueryRow(ctx, "SELECT current_user").Scan(&current); err != nil || current != role {
			t.Fatalf("current_user as %s = %q, %v", role, current, err)
		}
		return conn, role
	}
	setRole := func(conn *pgx.Conn, role string) error {
		_, err := conn.Exec(ctx, "SET ROLE "+pgx.Identifier{role}.Sanitize())
		return err
	}
	owner, _ := driver.BootstrapRole(db.RolePrefix, driver.PrincipalMigrationOwner)
	platformRole, _ := driver.BootstrapRole(db.RolePrefix, driver.PrincipalPlatformRole)
	runtimeConn, _ := as(driver.PrincipalRuntimeLogin)
	if err := setRole(runtimeConn, owner); err == nil {
		t.Error("runtime login SET ROLE migration owner succeeded")
	}
	if err := setRole(runtimeConn, platformRole); err == nil {
		t.Error("runtime login SET ROLE platform role succeeded")
	}
	roleAdminConn, _ := as(driver.PrincipalRoleAdmin)
	if err := setRole(roleAdminConn, owner); err == nil {
		t.Error("role-admin login SET ROLE migration owner succeeded")
	}
	if err := setRole(roleAdminConn, platformRole); err == nil {
		t.Error("role-admin login SET ROLE platform role succeeded")
	}
	migrationConn, _ := as(driver.PrincipalMigrationLogin)
	if err := setRole(migrationConn, owner); err != nil {
		t.Errorf("migration login SET ROLE migration owner: %v", err)
	}
	platformConn, _ := as(driver.PrincipalPlatformLogin)
	if err := setRole(platformConn, platformRole); err != nil {
		t.Errorf("platform login SET ROLE platform role: %v", err)
	}
}

// TestBootstrapFileOnDSN runs the bootstrap file as a deployment does, with no code of ours:
// the prefix is a setting of the session, given in its start options as PGOPTIONS gives it.
// Without the setting, or with a prefix out of the grammar, it names the setting and makes no
// role; run twice, it fails and leaves the site as it was (ADR-064 decision 23).
func TestBootstrapFileOnDSN(t *testing.T) {
	needDSN(t)
	db := sqlfake.New(t)
	run := func(options string) error {
		cfg, err := pgx.ParseConfig(db.DSN)
		if err != nil {
			t.Fatal(err)
		}
		cfg.RuntimeParams["options"] = options
		conn, err := pgx.ConnectConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close(t.Context())
		_, err = conn.Exec(t.Context(), driver.BootstrapSQL)
		return err
	}
	roles := func(want string) {
		t.Helper()
		if got, err := Column(t.Context(), db, `SELECT count(*)::text FROM pg_roles WHERE rolname LIKE '`+db.RolePrefix+`%'`); err != nil || got[0] != want {
			t.Errorf("%v roles of the site, %v; want %s", got, err, want)
		}
	}
	const setting = "-c aiops.bootstrap_role_prefix="
	for _, options := range []string{"", setting, setting + strings.TrimSuffix(db.RolePrefix, "_"), setting + "Sitea_", setting + "abcdefghijklmno_"} {
		if err := run(options); err == nil || !strings.Contains(err.Error(), "aiops.bootstrap_role_prefix") {
			t.Errorf("the bootstrap with the options %q: %v; want a refusal that names the setting", options, err)
		}
	}
	roles("0")
	if err := run(setting + db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	if err := run(setting + db.RolePrefix); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("a second run of the bootstrap: %v", err)
	}
	roles("6")
	login, err := BootstrapDSN(db.DSN, db.RolePrefix, driver.PrincipalRuntimeLogin)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(t.Context(), login)
	if err != nil {
		t.Fatalf("the runtime login: %v", err)
	}
	_ = conn.Close(t.Context())
}
