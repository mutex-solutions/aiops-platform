// SPDX-License-Identifier: Apache-2.0

package sqlfake

import (
	"bytes"
	"context"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
)

// The order of ADR-064 decision 37: the DSN, a container where a runtime is present, the
// embedded engine. An engine that fails is reported and no other takes its place, and
// every failure is ErrNoEngine, which names the variable.
func TestSourceOrder(t *testing.T) {
	boom, stopped := errors.New("boom"), false
	server := func(dsn string, err error) func(context.Context) (Container, error) {
		return func(context.Context) (Container, error) {
			return Container{DSN: dsn, Stop: func(context.Context) error { stopped = true; return nil }}, err
		}
	}
	for _, c := range []struct {
		name                string
		dsn                 string
		runtime             bool
		container, embedded func(context.Context) (Container, error)
		engine              Engine
		want                string
		err                 string
	}{
		{"the DSN before all", " postgres://dsn ", true, nil, nil, EngineDSN, "postgres://dsn", ""},
		{"a container where a runtime is", " ", true, server("container", nil), nil, EngineContainer, "container", ""},
		{"the embedded engine last", "", false, nil, server("embedded", nil), EngineEmbedded, "embedded", ""},
		{"a container that fails", "", true, server("", boom), nil, "", "", "the container engine: boom"},
		{"a container with no DSN", "", true, server(" ", nil), nil, "", "", "it reported no DSN"},
		{"an embedded engine that fails", "", false, nil, server("", boom), "", "", "the embedded engine: boom"},
	} {
		t.Run(c.name, func(t *testing.T) {
			stopped = false
			b := &config{env: func(k string) string { return map[string]string{"AIOPS_TEST_DSN": c.dsn}[k] },
				runtime: func(context.Context) bool { return c.runtime }}
			WithContainer(c.container)(b)
			WithEmbedded(c.embedded)(b)
			src, err := selectSource(t.Context(), b)
			if c.err != "" {
				if !errors.Is(err, ErrNoEngine) || !strings.Contains(err.Error(), "AIOPS_TEST_DSN") || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("selectSource = %v, want ErrNoEngine naming AIOPS_TEST_DSN and %q", err, c.err)
				}
				if strings.Contains(c.err, "boom") != errors.Is(err, boom) || strings.Contains(c.err, "no DSN") != stopped {
					t.Fatalf("the cause is lost or the server without a DSN runs on: %v, stopped %t", err, stopped)
				}
				return
			}
			if err != nil || src.engine != c.engine || src.dsn != c.want {
				t.Fatalf("selectSource = %+v, %v; want %s on %s", src, err, c.want, c.engine)
			}
			if err := stopSource(t.Context(), src); err != nil || stopped != (c.engine != EngineDSN) {
				t.Fatalf("stopSource = %v, stopped %t", err, stopped)
			}
		})
	}
}

func TestDrawNamesAreUniqueAndValid(t *testing.T) {
	a, pa, err := drawNames(bytes.NewReader(bytes.Repeat([]byte{0}, 14)))
	if err != nil {
		t.Fatal(err)
	}
	b, pb, err := drawNames(bytes.NewReader(bytes.Repeat([]byte{0xff}, 14)))
	if err != nil {
		t.Fatal(err)
	}
	if a == b || pa == pb {
		t.Fatalf("names repeat: %q/%q and %q/%q", a, pa, b, pb)
	}
	databasePrefixRE, rolePrefixRE := regexp.MustCompile(`^aiops_sqlfake_[0-9a-f]{16}$`), regexp.MustCompile(`^[a-z][a-z0-9]{13}_$`)
	if !databasePrefixRE.MatchString(a) || !databasePrefixRE.MatchString(b) || len(pa) != 15 || !rolePrefixRE.MatchString(pa) {
		t.Fatalf("invalid names: %q/%q %q/%q", a, pa, b, pb)
	}
	if _, _, err := drawNames(bytes.NewReader(make([]byte, 3))); err == nil {
		t.Fatal("short random source accepted")
	}
}

func TestDatabaseDSNReplacesDatabase(t *testing.T) {
	got, err := databaseDSN("postgres://u:p@127.0.0.1:5432/postgres?sslmode=disable", "aiops_sqlfake_1")
	if err != nil || got != "postgres://u:p@127.0.0.1:5432/aiops_sqlfake_1?sslmode=disable" {
		t.Fatalf("databaseDSN URL = %q, %v", got, err)
	}
	got, err = databaseDSN("host=127.0.0.1 user=postgres dbname=old", "aiops_sqlfake_2")
	if err != nil || !strings.Contains(got, "dbname=aiops_sqlfake_2") || strings.Contains(got, "old") {
		t.Fatalf("databaseDSN keyword = %q, %v", got, err)
	}
	if _, err := databaseDSN("not a dsn", "x"); err == nil {
		t.Fatal("nonsense DSN accepted")
	}
}

// TestStructuralImports holds sqlfake to the standard library, sdk, pgx and no
// test-container library or other embedded engine than its own, which is held to the
// standard library and pgx (ADR-064 decisions 22 and 37).
func TestStructuralImports(t *testing.T) {
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{
		"github.com/jackc/pgx/v5":                                         true,
		"github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0":    true, // the type of a migrator
		"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0":        true,
		"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver": true,
		"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/fake":   true,
		"github.com/mutex-solutions/aiops-platform/sdk/kernel":            true,

		"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake/embedded": true,
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	engine, err := filepath.Glob(filepath.Join(dir, "embedded", "*.go"))
	if err != nil || len(engine) == 0 {
		t.Fatalf("no embedded engine: %v", err)
	}
	files = append(files, engine...)
	for _, p := range files {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, im := range f.Imports {
			path := strings.Trim(im.Path.Value, `"`)
			if strings.Contains(strings.SplitN(path, "/", 2)[0], ".") && !allowed[path] {
				t.Errorf("%s imports %s", filepath.Base(p), path)
			}
			if strings.Contains(path, "testcontainers") || strings.Contains(path, "embedded-postgres") {
				t.Errorf("%s imports %s, a forbidden engine", filepath.Base(p), path)
			}
		}
	}
	if reflect.TypeFor[Engine]().Kind() != reflect.String {
		t.Fatal("Engine is not a string type")
	}
}

// onEmbedded are the options of a case on the embedded engine, which runs, and fetches
// its archive, only where AIOPS_TEST_EMBEDDED is 1, whatever AIOPS_TEST_DSN names.
func onEmbedded(t *testing.T) Option {
	if os.Getenv("AIOPS_TEST_EMBEDDED") != "1" {
		t.Skip("set AIOPS_TEST_EMBEDDED=1 to run the case on the embedded engine")
	}
	return WithEnv(func(string) string { return "" })
}

func TestOpenOnEmbedded(t *testing.T) { openTwice(t, EngineEmbedded, onEmbedded(t)) }

// TestOpenOnDSN exercises a real server only when AIOPS_TEST_DSN is set; without it,
// the skip names the variable.
func TestOpenOnDSN(t *testing.T) {
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("AIOPS_TEST_DSN is unset; set it to run the PostgreSQL integration case")
	}
	openTwice(t, EngineDSN)
}

// openTwice opens two bundles, and checks that each is a database of its own that answers
// and that Close drops.
func openTwice(t *testing.T, engine Engine, opts ...Option) {
	ctx := t.Context()
	a, err := Open(ctx, opts...)
	if err != nil {
		t.Fatalf("Open = %v", err)
	}
	b, err := Open(ctx, opts...)
	if err != nil {
		_ = a.Close(ctx)
		t.Fatalf("second Open = %v", err)
	}
	if a.Database == b.Database || a.RolePrefix == b.RolePrefix {
		t.Fatalf("instances share names: %q/%q and %q/%q", a.Database, a.RolePrefix, b.Database, b.RolePrefix)
	}
	for _, x := range []*Bundle{a, b} {
		if x.Engine != engine {
			t.Errorf("the engine is %s, want %s", x.Engine, engine)
		}
		conn, err := pgx.Connect(ctx, x.DSN)
		if err != nil {
			t.Fatalf("connect %s: %v", x.Database, err)
		}
		var one int
		if err := conn.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil || one != 1 {
			t.Fatalf("query on %s = %d, %v", x.Database, one, err)
		}
		_ = conn.Close(ctx)
		if err := x.Close(ctx); err != nil {
			t.Fatalf("Close %s: %v", x.Database, err)
		}
		if conn, err := pgx.Connect(ctx, x.ServerDSN); err == nil {
			var n int
			_ = conn.QueryRow(ctx, "SELECT count(*) FROM pg_database WHERE datname = $1", x.Database).Scan(&n)
			_ = conn.Close(ctx)
			if n != 0 {
				t.Errorf("database %s was not dropped", x.Database)
			}
		}
	}
}

func TestRoleAndParticipantHelpers(t *testing.T) {
	b := &Bundle{RolePrefix: "sf0123456789ab_"}
	role, err := b.Role(driver.RoleKindPlugin, "kv_postgres")
	if err != nil || role != "sf0123456789ab_p_kv_postgres" {
		t.Fatalf("Role = %q, %v", role, err)
	}
	p, m, err := b.ParticipantRoles("kv_postgres")
	if err != nil || p != "sf0123456789ab_p_kv_postgres" || m != "sf0123456789ab_m_kv_postgres" {
		t.Fatalf("ParticipantRoles = %q, %q, %v", p, m, err)
	}
	boot, err := b.BootstrapRole(driver.PrincipalRuntimeLogin)
	if err != nil || boot != "sf0123456789ab_s_runtime_login" {
		t.Fatalf("BootstrapRole = %q, %v", boot, err)
	}
	if _, err := b.Role(driver.RoleKindPlugin, "Bad-Name"); err == nil {
		t.Fatal("invalid schema/role name accepted")
	}
	if _, _, err := b.ParticipantRoles(""); err == nil {
		t.Fatal("empty participant namespace accepted")
	}
}

func TestProvisionSchemaRejectsInvalidNameWithoutServer(t *testing.T) {
	b := &Bundle{RolePrefix: "sf0123456789ab_"}
	if _, _, err := b.ProvisionSchema(t.Context(), SchemaRequest{Name: "Bad Name"}); err == nil {
		t.Fatal("invalid schema name accepted without a server")
	}
}

func TestStructuralUsesSharedDriverApplier(t *testing.T) {
	src, err := os.ReadFile("sqlfake.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	if !strings.Contains(text, "driver.ApplySchema") {
		t.Error("sqlfake does not provision through the shared driver applier")
	}
	if !strings.Contains(text, "Digest: q.CatalogDigest") {
		t.Error("sqlfake does not forward the catalog digest to the shared driver applier")
	}
	if strings.Contains(text, "CREATE POLICY") || strings.Contains(text, "current_setting('aiops.tenant'") {
		t.Error("sqlfake duplicates tenant policy SQL instead of using the driver")
	}
}

func TestProvisionSchemaOnDSN(t *testing.T) {
	if os.Getenv("AIOPS_TEST_DSN") == "" && os.Getenv("AIOPS_TEST_EMBEDDED") != "1" {
		t.Skip("set AIOPS_TEST_DSN, or AIOPS_TEST_EMBEDDED=1, to run the PostgreSQL schema/RLS integration case")
	}
	ctx := t.Context()
	b, err := Open(ctx)
	if err != nil {
		t.Fatalf("Open = %v", err)
	}
	ms := []driver.Migration{{Version: 1, Mark: driver.Expand, Name: "0001_expand_init.sql", SQL: "CREATE TABLE entries (tenant_id text NOT NULL, id text PRIMARY KEY);"}}
	digest := strings.Repeat("a", 64)
	spec, ver, err := b.ProvisionSchema(ctx, SchemaRequest{Name: "kv_postgres", Maintenance: true, Migrations: ms, CatalogDigest: digest})
	if err != nil || ver != 1 || spec.Role == "" || len(spec.MaintenanceRoles) != 1 {
		t.Fatalf("ProvisionSchema = %+v, %d, %v", spec, ver, err)
	}
	if _, _, err := b.ProvisionSchema(ctx, SchemaRequest{Name: "kv_postgres", Maintenance: true, Migrations: ms, CatalogDigest: strings.Repeat("b", 64)}); err == nil {
		t.Fatal("ProvisionSchema accepted a different catalog digest against the recorded one")
	}
	conn, err := pgx.Connect(ctx, b.DSN)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	var forced, tenantPolicies int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='kv_postgres' AND c.relname='entries' AND c.relrowsecurity AND c.relforcerowsecurity`).Scan(&forced); err != nil || forced != 1 {
		t.Fatalf("forced RLS = %d, %v", forced, err)
	}
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_policy p JOIN pg_class c ON c.oid=p.polrelid JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='kv_postgres' AND c.relname='entries'`).Scan(&tenantPolicies); err != nil || tenantPolicies != 2 {
		t.Fatalf("policies = %d, %v", tenantPolicies, err)
	}
	_ = conn.Close(ctx)
	prefix := b.RolePrefix
	if err := b.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if conn, err := pgx.Connect(ctx, b.ServerDSN); err == nil {
		var roles int
		_ = conn.QueryRow(ctx, `SELECT count(*) FROM pg_roles WHERE starts_with(rolname, $1)`, prefix).Scan(&roles)
		_ = conn.Close(ctx)
		if roles != 0 {
			t.Errorf("%d roles under %q were not dropped", roles, prefix)
		}
	}
}

// TestTwoInstancesOnOneServerOnDSN runs two throwaway databases and role prefixes on
// one PostgreSQL server (ADR-064 decision 37): each provisions the same schema name
// independently, closing one leaves the other usable, and the prefixes never collide.
func TestTwoInstancesOnOneServerOnDSN(t *testing.T) {
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("AIOPS_TEST_DSN is unset; set it to run the PostgreSQL two-instance integration case")
	}
	provisionTwo(t)
}

// TestTwoInstancesOnEmbedded is the same on two servers of the embedded engine.
func TestTwoInstancesOnEmbedded(t *testing.T) { provisionTwo(t, onEmbedded(t)) }

func provisionTwo(t *testing.T, opts ...Option) {
	ctx := t.Context()
	a, err := Open(ctx, opts...)
	if err != nil {
		t.Fatalf("Open a = %v", err)
	}
	b, err := Open(ctx, opts...)
	if err != nil {
		_ = a.Close(ctx)
		t.Fatalf("Open b = %v", err)
	}
	ms := []driver.Migration{{Version: 1, Mark: driver.Expand, Name: "0001_expand_init.sql", SQL: "CREATE TABLE entries (tenant_id text NOT NULL, id text PRIMARY KEY);"}}
	errs := make(chan error, 2)
	for _, x := range []*Bundle{a, b} {
		go func(x *Bundle) {
			_, _, err := x.ProvisionSchema(ctx, SchemaRequest{Name: "kv_postgres", Maintenance: true, Migrations: ms})
			errs <- err
		}(x)
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatalf("ProvisionSchema concurrently: %v", err)
		}
	}
	if a.Database == b.Database || a.RolePrefix == b.RolePrefix {
		t.Fatalf("instances share names: %q/%q and %q/%q", a.Database, a.RolePrefix, b.Database, b.RolePrefix)
	}
	if err := a.Close(ctx); err != nil {
		t.Fatalf("Close a: %v", err)
	}
	conn, err := pgx.Connect(ctx, b.DSN)
	if err != nil {
		t.Fatalf("connect b after closing a: %v", err)
	}
	var rows int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM kv_postgres.entries`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("b schema after closing a = %d, %v", rows, err)
	}
	_ = conn.Close(ctx)
	if err := b.Close(ctx); err != nil {
		t.Fatalf("Close b: %v", err)
	}
}
