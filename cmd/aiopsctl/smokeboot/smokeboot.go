// SPDX-License-Identifier: Apache-2.0

// Package smokeboot is the throwaway PostgreSQL store and bootstrap of plugin smoke
// (ADR-064 decisions 8, 22, 35, 37 and 58). It lives under cmd/aiopsctl, the check
// runner of aiopsctl, which may import sdk/testkit/sqlfake and pgx; internal/authoring,
// the toolbox library that aiopsctl links, keeps free of them (07-c4-plugin-sdk.md:33,
// 47; 08-profiles-roadmap-adrs.md:1258).
package smokeboot

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot/intrees"
	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// smokeBound bounds the boot of the test-only profile and its stop.
const smokeBound = 2 * time.Minute

// AnyPorts is the patch that puts the listeners of http-server on ports that the system
// picks, for a server that a test boots with aiops-base beside others on one host.
const AnyPorts = "- {id: http-server, config: {listen: {public: \"127.0.0.1:0\", internal: \"127.0.0.1:0\", edge: \"127.0.0.1:0\"}}}\n"

// Boot boots the test-only profile of plugin smoke with the stores of AIOPS_TEST_DSN and
// AIOPS_TEST_S3; see BootWithDSN.
func Boot(ctx context.Context, aiops string, manifest []byte, dir, home string, progress io.Writer) ([]launch.RowWait, error) {
	return BootWithDSN(ctx, aiops, manifest, dir, home, os.Getenv("AIOPS_TEST_DSN"), os.Getenv("AIOPS_TEST_S3"), progress)
}

// BootWithDSN boots the test-only profile of plugin smoke with the server aiops in a new home: the
// aiops-core and aiops-base bundles that the server ships (ADR-060 decision 27; ADR-064 decisions 34 and
// 35), the release's, and the bundle of the plugin in dir, each of whose rows a --patch file enables
// (ADR-060 decision 58, reading 1). sqlfake makes a throwaway database and role prefix on the server of dsn, or with none on
// its embedded engine (ADR-064 decision 37), with the bootstrap roles applied, and the aiops-base rows read
// the files of Refs, which name that database and the bucket of s3, from the home's refs directory through
// --refs-dir, so the required keys are provided by their real rows without weakening the server rule
// (ADR-064 decision 35). The rows of a plugin of tenant scope are its copies in the trees of two tenants
// (intrees). It returns each row's state and what it waits for once the boot settled, from run/status.json,
// and stops the server; a row of the plugin that did not mount, as one the gate denied, fails it. The home
// trusts the distribution whose signed manifest the server embeds, manifest, which this smoke built:
// trust.yaml lists a throwaway key among distributions, and the record of the manifest names it, as dist
// use writes it once a signature verifies; boot verifies no signature (ADR-020 decisions 10 and 12).
func BootWithDSN(ctx context.Context, aiops string, manifest []byte, dir, home, dsn, s3 string, progress io.Writer) ([]launch.RowWait, error) {
	if strings.TrimSpace(s3) == "" {
		return nil, fmt.Errorf("plugin smoke boot needs --s3 (or AIOPS_TEST_S3), the URL of the object test store: the row blob-s3 of aiops-base names it (ADR-064 decisions 34 and 37)")
	}
	bundle, noBundle := os.ReadFile(filepath.Join(dir, "bundle.yaml"))
	trees, err := intrees.Of(dir)
	if err := errors.Join(noBundle, err); err != nil {
		return nil, err
	}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	id, digest := sha256.Sum256(der), sha256.Sum256(manifest)
	pub := strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})))
	trust := "distributions:\n  - key: |\n      " + strings.ReplaceAll(pub, "\n", "\n      ") + "\n"
	record := fmt.Sprintf("kind: distribution\ndigest: sha256:%x\nsigner: %s\n", digest, base64.StdEncoding.EncodeToString(id[:]))
	// The rows of the plugin's bundle, by their ids in the profile.
	alone := fstest.MapFS{"profiles/smoke/profile.yaml": {Data: []byte("bundles: [plugin]\n")}, "bundles/plugin/bundle.yaml": {Data: bundle}}
	c, _, err := boot.Compose(boot.Sources{Profile: "smoke", Home: alone, Bundles: alone}, boot.Options{})
	if err != nil {
		return nil, err
	}
	db, err := sqlfake.Open(ctx, sqlfake.WithEnv(func(string) string { return dsn }))
	if err != nil {
		return nil, fmt.Errorf("plugin smoke: PostgreSQL test store: %w", err)
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := db.Close(cctx); err != nil {
			fmt.Fprintf(progress, "smoke: drop the throwaway database: %v\n", err)
		}
	}()
	if err := ApplyBootstrap(ctx, db.DSN, db.RolePrefix); err != nil {
		return nil, err
	}
	refs, err := Refs(db.DSN, db.RolePrefix, s3)
	if err != nil {
		return nil, err
	}
	patch := "# plugin smoke: the rows of the plugin enabled, and aiops-base on the throwaway database\n" +
		"# and role prefix and on any free ports.\n" +
		fmt.Sprintf("- {id: sql-postgres, config: {dsn: \"${file:sql-runtime-dsn}\", rolePrefix: %q}}\n", db.RolePrefix) +
		fmt.Sprintf("- {id: sql-platform, config: {platformDsn: \"${file:sql-platform-dsn}\", migrationDsn: \"${file:sql-migration-dsn}\", roleAdminDsn: \"${file:sql-role-admin-dsn}\", rolePrefix: %q}}\n", db.RolePrefix) +
		fmt.Sprintf("- {id: durable, config: {rolePrefix: %q}}\n", db.RolePrefix) + AnyPorts + trees.Patch()
	var expected []string
	for _, r := range c.Rows {
		patch += fmt.Sprintf("- {id: %q, enabled: true}\n", r.ID)
		expected = append(expected, trees.Entries(r.ID, r.Plugin)...)
	}
	files := map[string][]byte{"profiles/smoke/profile.yaml": []byte("bundles: [aiops-core, aiops-base, plugin]\n"), "bundles/plugin/bundle.yaml": bundle,
		"smoke.patch.yml": []byte(patch), "trust.yaml": []byte(trust), "limits.yaml": []byte("loadDeadline: 10s\n"),
		fmt.Sprintf("verified/sha256-%x/record.yaml", digest): []byte(record), "verified/current": fmt.Appendf(nil, "sha256:%x\n", digest)}
	for name, data := range refs {
		files["refs/"+name] = data
	}
	for name, data := range files {
		p := filepath.Join(home, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, data, 0o600)); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, smokeBound)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.Command(aiops, "--profile", "smoke", "--home", home, "--patch", filepath.Join(home, "smoke.patch.yml"), "--refs-dir", filepath.Join(home, "refs"),
		"--limits", filepath.Join(home, "limits.yaml")) // the defaults of a release, also for a server that embeds shorter ones: durable makes its schemas here
	cmd.Env, cmd.Stdout, cmd.Stderr = []string{"HOME=" + home}, &out, &out
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	defer func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(smokeBound):
			_ = cmd.Process.Kill()
			<-exited
		}
		fmt.Fprintf(progress, "smoke: the server of the throwaway distribution:\n%s", out.String())
	}()
	status := filepath.Join(runfile.Dir(home), serve.StatusFile)
	for tick := time.NewTicker(50 * time.Millisecond); ; {
		var s serve.Status
		b, err := os.ReadFile(status)
		if err == nil && json.Unmarshal(b, &s) == nil && (s.Phase == string(boot.PhaseRunning) || s.Phase == string(boot.PhaseStopped)) {
			var rows []launch.RowWait
			mounted := map[string]bool{}
			for _, r := range s.Rows {
				rows, mounted[r.ID] = append(rows, launch.RowWait{ID: r.ID, State: kernel.State(r.State), WaitsFor: r.WaitsFor}), true
			}
			if s.Phase == string(boot.PhaseStopped) {
				return rows, fmt.Errorf("the test-only profile did not boot: exit %d: %s", s.Exit, s.Detail)
			}
			missing := slices.DeleteFunc(slices.Clone(expected), func(id string) bool { return mounted[id] })
			switch settled := trees.Settled(rows, missing); {
			case settled && len(missing) > 0:
				return rows, fmt.Errorf("the rows %s of the plugin did not mount in the test-only profile: the server says why", strings.Join(missing, ", "))
			case settled:
				return rows, nil
			}
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("the test-only profile did not boot within %s: %w", smokeBound, ctx.Err())
		case err := <-exited:
			exited <- err
			return nil, fmt.Errorf("the server of the throwaway distribution exited before it ran the test-only profile: %v: %s", err, strings.TrimSpace(out.String()))
		case <-tick.C:
		}
	}
}

// Refs returns the files that the rows of aiops-base name through ${file:}, by name: the
// DSN of each login of the site bootstrapped under prefix on the database of dsn, a random
// key of kek-local-file, and what blob-s3 needs of s3, the object test store as the URL
// http://<key id>:<secret>@<host>:<port>/<bucket> (ADR-064 decisions 23, 34 and 36). Those of
// aiops-datasources name stores that nobody serves.
func Refs(dsn, prefix, s3 string) (map[string][]byte, error) {
	u, err := url.Parse(s3)
	if err != nil || u.Host == "" || u.User == nil || len(u.Path) < 2 { // without its text, which holds a key
		return nil, errors.New("the object test store is no URL of the form http://<key id>:<secret>@<host>:<port>/<bucket>")
	}
	secret, _ := u.User.Password()
	kek := make([]byte, 32)
	_, _ = rand.Read(kek) // it never fails
	refs := map[string][]byte{"kek-key": kek, "s3-endpoint": []byte(u.Scheme + "://" + u.Host), "s3-bucket": []byte(u.Path[1:]),
		"s3-access-key": []byte(u.User.Username()), "s3-secret-key": []byte(secret)}
	for _, store := range []string{"metrics-query-url", "logs-query-url", "traces-query-url"} {
		refs[store] = []byte("http://127.0.0.1:9")
	}
	for name, principal := range map[string]string{"sql-runtime-dsn": driver.PrincipalRuntimeLogin, "sql-platform-dsn": driver.PrincipalPlatformLogin,
		"sql-migration-dsn": driver.PrincipalMigrationLogin, "sql-role-admin-dsn": driver.PrincipalRoleAdmin} {
		login, err := BootstrapDSN(dsn, prefix, principal)
		if err != nil {
			return nil, err
		}
		refs[name] = []byte(login)
	}
	return refs, nil
}

// ApplyBootstrap runs the bootstrap file that the release ships on the throwaway database
// of dsn, for the role prefix (ADR-064 decision 23).
func ApplyBootstrap(ctx context.Context, dsn, prefix string) error {
	if err := driver.ValidateRolePrefix(prefix); err != nil {
		return fmt.Errorf("plugin smoke: bootstrap role prefix: %w", err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return fmt.Errorf("plugin smoke: connect to the throwaway database for bootstrap: %w", err)
	}
	defer conn.Close(ctx)
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		return driver.Bootstrap(ctx, tx, prefix)
	})
}

// InspectSchema reads one registry entry and checks that its table still exists
// in the throwaway database. An absent entry returns version zero. The test
// distribution needs no driver import or general-purpose query interface.
func InspectSchema(ctx context.Context, db *sqlfake.Bundle, pluginID, table string) (version int, detached, kept bool, err error) {
	conn, err := pgx.Connect(ctx, db.DSN)
	if err != nil {
		return 0, false, false, err
	}
	defer conn.Close(ctx)
	err = conn.QueryRow(ctx, `SELECT version, state = 'detached',
		to_regclass(format('%I.%I', schema_name, $2::text)) IS NOT NULL
		FROM durable.durable_schema WHERE plugin_id=$1`, pluginID, table).Scan(&version, &detached, &kept)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return
}

// Exec runs statements in the throwaway database, which the process under test is not asked
// about.
func Exec(ctx context.Context, db *sqlfake.Bundle, statements string) error {
	conn, err := pgx.Connect(ctx, db.DSN)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	_, err = conn.Exec(ctx, statements)
	return err
}

// Column returns the first column of a query in the throwaway database, as text, which the
// process under test is not asked about.
func Column(ctx context.Context, db *sqlfake.Bundle, query string) ([]string, error) {
	conn, err := pgx.Connect(ctx, db.DSN)
	if err != nil {
		return nil, err
	}
	defer conn.Close(ctx)
	rows, err := conn.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// HoldKVEntry makes the store of kv-postgres hold one entry, or none, of a scope that no
// row has. The process under test is not asked.
func HoldKVEntry(ctx context.Context, db *sqlfake.Bundle, held bool) error {
	return Exec(ctx, db, map[bool]string{
		true:  `INSERT INTO kv_postgres.entries (tenant_id, scope, key, value) VALUES ('default', 'aiops-test/nobody', 'k', '')`,
		false: `DELETE FROM kv_postgres.entries`,
	}[held])
}

// BootstrapDSN returns the DSN of one bootstrap principal for the throwaway database:
// the same host, port and database as dsn, with the login user replaced by the
// prefixed principal name (the test store accepts logins by trust authentication). The
// host may be in the query alone, as the directory of a socket is.
func BootstrapDSN(dsn, prefix, principal string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil || u.Host == "" && u.Query().Get("host") == "" || u.Path == "" {
		return "", fmt.Errorf("plugin smoke: invalid PostgreSQL DSN for a bootstrap login")
	}
	role, err := driver.BootstrapRole(prefix, principal)
	if err != nil {
		return "", err
	}
	u.User = url.User(role)
	return u.String(), nil
}
