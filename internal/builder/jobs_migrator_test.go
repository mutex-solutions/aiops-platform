// SPDX-License-Identifier: Apache-2.0

package builder_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/modsrc"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// A provider of jobs outside the release, testdata/jobsmigrator, applies its schema through
// the migrator of its own library with no change to the core (ADR-064 decisions 27 and 43):
// dist build refuses it while dist.yaml does not list it as a provider of jobs, and builds
// it when it does; plugin check passes it with the signed manifest of that site, and with
// that of the release says that the clause on its migrator waits for such a manifest; and
// the binary of the site prints the departure, applies the schema, and runs the installed
// provider in the role that the migrator granted, with events-outbox over it. The release is
// the repository's, built from its modules as a site has them.
func TestThirdPartyJobsMigrator(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a site from nothing with the pinned toolchain; make builder runs it")
	}
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("requires the PostgreSQL test store")
	}
	const version, module, id = "v0.2.0-jobs.test", "example.com/acme/jobsline", "acme/jobs-line"
	ctx := t.Context()
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	src, cache, scratch := t.TempDir(), t.TempDir(), t.TempDir()
	if err := builder.Serve(repo, version, src); err != nil {
		t.Fatal(err)
	}
	modsrc.Fill(t, repo, src)

	// The module, as its author has it: resolved from the module source of the release.
	dir := filepath.Join(scratch, "jobsline")
	jobsLine(t, repo, dir)
	author := append(os.Environ(), "GOPROXY=file://"+filepath.ToSlash(src), "GOSUMDB=off", "GONOSUMDB=", "GOPRIVATE=", "GOWORK=off", "GOTOOLCHAIN=local",
		"GOFLAGS=-mod=mod -modcacherw", "GOMODCACHE="+filepath.Join(scratch, "mod"))
	run := func(dir string, env []string, name string, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, name, args...)
		var out, errOut bytes.Buffer
		cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, env, &out, &errOut
		err := cmd.Run()
		if err != nil {
			err = fmt.Errorf("%s %s: %w\n%s", filepath.Base(name), strings.Join(args, " "), err, errOut.String())
		}
		return out.String(), err
	}
	// -e: a test of a dependency imports a module that no build of the release needs, and
	// the source serves none of it.
	if _, err := run(dir, author, "go", "mod", "tidy", "-e"); err != nil {
		t.Fatal(err)
	}
	ctl, home := filepath.Join(scratch, "aiopsctl"), t.TempDir()
	if _, err := run(repo, os.Environ(), "go", slices.Concat([]string{"build"}, plugingen.BuildFlags, []string{"-o", ctl, "./cmd/aiopsctl"})...); err != nil {
		t.Fatal(err)
	}
	own, err := os.ReadFile(filepath.Join(repo, "dist", "distribution.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	trusted.Write(t, home, own)
	// check runs plugin check and returns the outcome of each step, with its findings.
	check := func(home, ctl string, args ...string) (outcomes, findings []string, attested bool) {
		t.Helper()
		out, err := run(dir, append(author, "AIOPS_HOME="+home), ctl, append([]string{"plugin", "check", "--json"}, args...)...)
		var rep operations.CheckReport
		if jerr := json.Unmarshal([]byte(out), &rep); jerr != nil || len(rep.Steps) != 8 {
			t.Fatalf("plugin check %v: %v, %v\n%s", args, err, jerr, out)
		}
		for _, s := range rep.Steps {
			outcomes = append(outcomes, s.Outcome)
			for _, d := range s.Diagnostics {
				findings = append(findings, fmt.Sprintf("%d %t %s", s.N, d.Warning, d.Text))
			}
		}
		return outcomes, findings, len(rep.Attestation) > 0
	}
	pass, none := operations.StepPass, operations.StepNotApplicable
	// The release binds jobs and the keys that a provider of it needs, and says nothing of
	// the migrator, whose clause waits for the manifest of a site.
	got, findings, _ := check(home, ctl, "--write")
	if want := []string{pass, pass, pass, pass, pass, none, operations.StepFail, operations.StepSkipped}; !slices.Equal(got, want) {
		t.Fatalf("plugin check against the release: %v, want %v\n%s", got, want, strings.Join(findings, "\n"))
	}
	open := false
	for _, f := range findings {
		if strings.HasPrefix(f, "7 false ") && !strings.Contains(f, "is not in its binding") {
			t.Errorf("plugin check against the release denies more than the bindings: %s", f)
		}
		open = open || strings.HasPrefix(f, "7 true ") && strings.Contains(f, "migrator is not evaluated: the site distribution manifest may add the plugin")
	}
	if !open {
		t.Errorf("plugin check against the release does not say that the clause on the migrator is not evaluated:\n%s", strings.Join(findings, "\n"))
	}

	// The release, and a site on it.
	input, err := os.ReadFile(filepath.Join(repo, "dist", "dist.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := boot.ReadDistribution("distribution.yaml", own)
	if err != nil {
		t.Fatal(err)
	}
	statements := map[string]string{} // of the suites, which plugingen ran in the repository
	for id, p := range d.Plugins {
		statements[id] = string(p.Attestation)
	}
	release, err := builder.ReleaseManifest(ctx, builder.Request{Input: input, Root: version, ModCache: src, Cache: cache, Out: filepath.Join(scratch, "release")}, statements)
	if err != nil {
		t.Fatal(err)
	}
	reg := ocitest.New(t, ocitest.Options{})
	const name = "aiops/release"
	blob := reg.Blob(name, operations.DistributionLayer, release)
	m, _ := json.Marshal(map[string]any{"schemaVersion": 2, "mediaType": ocitest.ManifestType, "artifactType": "application/vnd.aiops.distribution.v1",
		"config": reg.Blob(name, ocitest.EmptyType, []byte("{}")), "layers": []ocitest.Descriptor{blob}})
	ref := reg.Host + "/" + name + "@" + reg.Manifest(name, "", ocitest.ManifestType, m).Digest
	sum := modsrc.Zip(t, src, module, "v0.1.0", dir)
	build := func(providers string) (builder.Result, string, error) {
		site := t.TempDir()
		yaml := fmt.Sprintf("release: %s\nplugins:\n  - {module: %s, version: v0.1.0, sum: %s}\nbindings:\n  providers: {%s}\n"+
			"  consumers: {drained: [%[5]s], moduleTable: [%[5]s], sqlDriver: [%[5]s]}\n", ref, module, sum, providers, id)
		if err := os.WriteFile(filepath.Join(site, "dist.yaml"), []byte(yaml), 0o644); err != nil {
			t.Fatal(err)
		}
		var printed bytes.Buffer
		r, err := builder.Build(ctx, builder.Request{DistYAML: filepath.Join(site, "dist.yaml"), Release: release, ModCache: src, Cache: cache,
			Out: filepath.Join(site, "build"), DSN: os.Getenv("AIOPS_TEST_DSN"), Progress: &printed})
		return r, printed.String(), err
	}
	if _, _, err := build(""); err == nil || !strings.Contains(err.Error(), "migrator") || !strings.Contains(err.Error(), `not in the allowed set of jobs ["aiops/jobs-queue"]`) {
		t.Errorf("dist build of a migrator that no manifest allows: %v", err)
	}
	site, printed, err := build("jobs: [" + id + "]")
	for _, want := range []string{"gate: check 7 Key and hook classes: pass\n", "suites: go test " + module + "/...: pass\n"} {
		if err != nil || !strings.Contains(printed, want) {
			t.Fatalf("dist build: %v; it printed no %q:\n%s", err, want, printed)
		}
	}

	// With the aiopsctl of the site, whose manifest allows the plugin, plugin check passes,
	// and the module is packed, signed and installed as any other. The database holds
	// nothing yet.
	db := sqlfake.New(t)
	h := siteHome(t, db, site.Manifest)
	got, findings, attested := check(h, site.Aiopsctl)
	if want := []string{pass, pass, pass, pass, pass, none, pass, none}; !slices.Equal(got, want) || !attested {
		t.Errorf("plugin check of the site: %v, attested %t, want %v\n%s", got, attested, want, strings.Join(findings, "\n"))
	}
	operator := append(author, "AIOPS_HOME="+h, "AIOPS_KEY_PASSWORD=test")
	artifact, key := filepath.Join(scratch, "artifact"), filepath.Join(scratch, "author")
	spec := ""
	for _, args := range [][]string{{"key", "generate", "author"}, {"trust", "add", key + ".pub", "--ids", "acme/*", "--runtimes", "inproc"},
		{"plugin", "pack", dir, "--out", artifact}, {"plugin", "sign", "--key", key + ".key", "--out", artifact},
		{"plugin", "push", reg.Host + "/jobs-line", "--out", artifact}, {"plugin", "install", "", "--profile", "dev"}} {
		if args[1] == "install" {
			args[2] = spec
		}
		out, err := run(scratch, operator, site.Aiopsctl, args...)
		if err != nil {
			t.Fatal(err)
		}
		if args[1] == "push" {
			spec = strings.TrimSpace(out)
		}
	}
	// The operator puts it in the place of jobs-queue, by one patch of the profile layer.
	const row = "jobs-line:jobs-line"
	layer := filepath.Join(h, "profiles", "dev", "aiops.patch.yml")
	b, err := os.ReadFile(layer)
	if err = errors.Join(err, os.WriteFile(layer, append(b, "- {id: jobs-queue, enabled: false}\n- {id: '"+row+"', enabled: true}\n"...), 0o600)); err != nil {
		t.Fatal(err)
	}

	log, err := os.Create(filepath.Join(scratch, "output"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd := exec.Command(site.Aiops, "--profile", "dev", "--home", h, "--refs-dir", filepath.Join(h, "refs"))
	cmd.Env, cmd.Stdout, cmd.Stderr = []string{"HOME=" + h}, log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	output := func() string { b, _ := os.ReadFile(log.Name()); return string(b) }
	states := func() map[string]string {
		var st serve.Status
		b, err := os.ReadFile(filepath.Join(runfile.Dir(h), serve.StatusFile))
		if err != nil || json.Unmarshal(b, &st) != nil || st.Phase != "running" {
			return nil
		}
		out := map[string]string{}
		for _, r := range st.Rows {
			out[r.ID] = r.State
		}
		return out
	}
	runs := func() bool { s := states(); return s[row] == "ACTIVE" && s["events-outbox"] == "ACTIVE" }
	for deadline := time.After(time.Minute); !runs(); {
		select {
		case err := <-ended:
			t.Fatalf("the site ended with %v:\n%s", err, output())
		case <-deadline:
			_ = cmd.Process.Kill()
			t.Fatalf("the provider is not ACTIVE: %v\n%s", states(), output())
		case <-time.After(50 * time.Millisecond):
		}
	}
	if !regexp.MustCompile(`(?m)^.*jobs.*` + id + `.*$`).MatchString(output()) {
		t.Errorf("boot prints no departure that names %s, a provider of jobs:\n%s", id, output())
	}
	// The migrator's grants are the whole of the rights: none of durable's own, no policy.
	role, err := driver.PluginRole(db.RolePrefix, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := smokeboot.Exec(ctx, db, fmt.Sprintf(`DO $$ BEGIN
	ASSERT (SELECT string_agg(table_name || ' ' || privilege_type, ', ' ORDER BY table_name, privilege_type) FROM information_schema.role_table_grants
		WHERE grantee = '%s') = '_aiops_schema_version SELECT, line_migration SELECT, line_worker INSERT, line_worker SELECT', 'the rights of the role';
	ASSERT (SELECT max(version) FROM acme__jobs_line.line_migration) = 2 AND (SELECT count(*) FROM acme__jobs_line.line_worker) = 1, 'the tables of the line';
	ASSERT NOT EXISTS (SELECT FROM pg_policies WHERE schemaname = 'acme__jobs_line'), 'no policy';
END $$`, role)); err != nil {
		t.Error(err)
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	if err := <-ended; err != nil {
		t.Errorf("the site ended with %v:\n%s", err, output())
	}
}

// jobsLine writes the module of testdata/jobsmigrator into dir, with the queue of
// aiops-test/jobs-test as its internal/queue.
func jobsLine(t *testing.T, repo, dir string) {
	t.Helper()
	err := os.CopyFS(dir, os.DirFS(filepath.Join("testdata", "jobsmigrator")))
	licence, lerr := os.ReadFile(filepath.Join(repo, "LICENSE"))
	if err = errors.Join(err, lerr, os.WriteFile(filepath.Join(dir, "LICENSE"), licence, 0o644)); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"plugin.go", "store.go"} {
		b, err := os.ReadFile(filepath.Join(repo, "test", "dist", "plugins", "jobs-test", name))
		if err != nil {
			t.Fatal(err)
		}
		s := strings.Replace(string(b), "\npackage jobstest\n", "\npackage queue\n", 1)
		s = regexp.MustCompile(`(?m)^var Plugin = .*$`).ReplaceAllString(s, "")
		if err := os.WriteFile(filepath.Join(dir, "internal", "queue", name), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// siteHome makes the home of a site on db that trusts signed, with the files that the rows
// of the shipped profile dev refer to, and that profile's layer for db.
func siteHome(t *testing.T, db *sqlfake.Bundle, signed []byte) string {
	t.Helper()
	h := t.TempDir()
	trusted.Write(t, h, signed)
	if err := smokeboot.ApplyBootstrap(t.Context(), db.DSN, db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	refs := map[string]string{"kek-key": strings.Repeat("k", 32)}
	for name, login := range map[string]string{"sql-runtime-dsn": driver.PrincipalRuntimeLogin, "sql-platform-dsn": driver.PrincipalPlatformLogin,
		"sql-migration-dsn": driver.PrincipalMigrationLogin, "sql-role-admin-dsn": driver.PrincipalRoleAdmin} {
		dsn, err := smokeboot.BootstrapDSN(db.DSN, db.RolePrefix, login)
		if err != nil {
			t.Fatal(err)
		}
		refs[name] = dsn
	}
	base, err := fs.ReadFile(dist.Shipped(), "bundles/aiops-base/bundle.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`\$\{file:([a-z0-9-]+)\}`).FindAllStringSubmatch(string(base), -1) {
		if _, ok := refs[m[1]]; !ok { // of a row that dials nothing here, such as an object store
			refs[m[1]] = map[bool]string{true: "http://127.0.0.1:1", false: "aiops-test"}[strings.Contains(m[1], "endpoint")]
		}
	}
	patch := fmt.Sprintf("- {id: sql-postgres, config: {dsn: \"${file:sql-runtime-dsn}\", rolePrefix: %[1]q}}\n"+
		"- {id: sql-platform, config: {platformDsn: \"${file:sql-platform-dsn}\", migrationDsn: \"${file:sql-migration-dsn}\", roleAdminDsn: \"${file:sql-role-admin-dsn}\", rolePrefix: %[1]q}}\n"+
		"- {id: durable, config: {rolePrefix: %[1]q}}\n", db.RolePrefix) + smokeboot.AnyPorts
	err = errors.Join(os.Mkdir(filepath.Join(h, "refs"), 0o700), os.MkdirAll(filepath.Join(h, "profiles", "dev"), 0o755),
		os.WriteFile(filepath.Join(h, "profiles", "dev", "aiops.patch.yml"), []byte(patch), 0o600))
	for name, v := range refs {
		err = errors.Join(err, os.WriteFile(filepath.Join(h, "refs", name), []byte(v), 0o600))
	}
	if err != nil {
		t.Fatal(err)
	}
	return h
}
