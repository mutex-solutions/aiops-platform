// SPDX-License-Identifier: Apache-2.0

package smokeboot_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/examples/caller"
	"github.com/mutex-solutions/aiops-platform/examples/scoped"
	"github.com/mutex-solutions/aiops-platform/internal/aiopsctl"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

// Two packs with no code, each one row of aiops/example-scoped, that aiopsctl packs, signs,
// pushes and installs into a running process with the stores of aiops-base (ADR-064 decisions
// 26, 33 and 43). Each reads and writes only its own entry, object and secret, which stand in
// the stores under its artifact, and a purge of one pack leaves the other's.
//
// The caller sends a message to every echoer that is there, so a put reaches one pack while
// the row of the other is not enabled.
func TestTwoPacksReadOnlyTheirOwnOnDSN(t *testing.T) {
	s3 := os.Getenv("AIOPS_TEST_S3")
	if os.Getenv("AIOPS_TEST_DSN") == "" || s3 == "" {
		t.Skip("AIOPS_TEST_DSN or AIOPS_TEST_S3 is unset; set both to run this case on PostgreSQL and the object test store")
	}
	smokeboot.BesideOthers(t)
	s := newPackSite(t, s3)
	// The bucket is the shared one of the store, so the packs have names of their own there.
	run := strings.ToLower(rand.Text()[:8])
	a, b := "pack-a-"+run, "pack-b-"+run
	for _, name := range []string{a, b} {
		s.install(name)
	}
	one := scoped.Values{KV: "one", Blob: "one", Secret: "one"}
	two := scoped.Values{KV: "two", Blob: "two", Secret: "two"}

	s.row("enable", a)
	s.put("one", a)
	s.row("enable", b)
	s.get("after the put of a", map[string]scoped.Values{a: one, b: {}})
	s.row("disable", a)
	s.put("two", b)
	s.row("enable", a)
	s.get("after the put of b", map[string]scoped.Values{a: one, b: two})
	s.holds("with both packs", run, "acme/"+a, "acme/"+b)

	drop := func(name string) {
		t.Helper()
		id := "acme/" + name
		s.ctl("plugin", "remove", id, "--profile", "dev")
		if code, r := s.try("plugin", "purge", id, "--confirm", "--profile", "dev"); code != 1 || !strings.Contains(r.errOut, "it waits as the approval ") {
			t.Fatalf("the first request for a purge of %s: exit %d, %q", id, code, r.errOut)
		}
		if err := smokeboot.Exec(t.Context(), s.db, harness.Approve); err != nil {
			t.Fatal(err)
		}
		if got := s.ctl("plugin", "purge", id, "--confirm", "--profile", "dev").errOut; !strings.HasSuffix(got, "purged blob "+id+"\npurged kv "+id+"\npurged secrets "+id+"\n") {
			t.Errorf("the purge of %s says %q", id, got)
		}
	}
	drop(a)
	s.get("after the purge of a", map[string]scoped.Values{b: two})
	s.holds("after the purge of a", run, "acme/"+b)
	drop(b)
	s.holds("after both purges", run)
}

// packSite is a running process of the test distribution on the shipped profile dev, the home
// that aiopsctl changes, and the two stores.
type packSite struct {
	t       *testing.T
	p       *harness.Proc
	db      *sqlfake.Bundle
	s3      *url.URL
	reg     string            // a registry
	env     map[string]string // of aiopsctl
	against string            // the signed manifest that the gate reads
	gets    int
}

func newPackSite(t *testing.T, s3 string) *packSite {
	t.Helper()
	s := &packSite{t: t, db: sqlfake.New(t), reg: ocitest.New(t, ocitest.Options{}).Host}
	if err := smokeboot.ApplyBootstrap(t.Context(), s.db.DSN, s.db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	files, err := smokeboot.Refs(s.db.DSN, s.db.RolePrefix, s3)
	if err != nil {
		t.Fatal(err)
	}
	s.s3, _ = url.Parse(s3) // Refs read it
	refs := t.TempDir()
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(refs, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bin := harness.Binary(t)
	const toys = "- insert:\n    - {id: spine, plugin: aiops-test/toy-spine, config: {workers: 2}%[1]s}\n    - {id: store, plugin: aiops-test/toy-provider%[1]s}\n"
	s.p, err = harness.Start(t, bin, harness.Options{Profile: "dev", Context: t.Context(), Limits: harness.ReleaseLimits, RefsDir: refs, Install: func(home string) error {
		return write(home, map[string]string{
			"profiles/dev/aiops.patch.yml": fmt.Sprintf(`- {id: sql-postgres, config: {dsn: "${file:sql-runtime-dsn}", rolePrefix: %[1]s}}
- {id: sql-platform, config: {platformDsn: "${file:sql-platform-dsn}", migrationDsn: "${file:sql-migration-dsn}", roleAdminDsn: "${file:sql-role-admin-dsn}", rolePrefix: %[1]s}}
- {id: durable, config: {rolePrefix: %[1]s}}
`, s.db.RolePrefix) + smokeboot.AnyPorts + harness.NewOperators(t).PeopleRows() +
				"- {id: stack-provisioning, enabled: false}\n" + // no gateway proves the stores of the tenant here
				"- {id: casefile, enabled: false}\n- {id: router, enabled: false}\n" + // the notice of the approval of a purge would leave entries of its own
				fmt.Sprintf(toys, ", roles: [api]") + `    - {id: state, plugin: aiops-test/test-state, roles: [api]}
    - {id: dispatch, plugin: aiops/example-dispatch, roles: [api], config: {deadline: 30s}}
    - {id: caller, plugin: aiops/example-caller, roles: [api]}
`,
			"profiles/cli/profile.yaml": "bundles: [aiops-core, aiops-cli, toys]\n",
			"bundles/toys/bundle.yaml":  fmt.Sprintf(toys, ""),
		})
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the output of the process:\n%s", s.p.Output())
		}
		s.p.Stop(10 * time.Second)
		s.p.Release()
	})
	s.active("plugin-manager", "durable", "secrets", "kv-postgres", "blob-s3", "caller")
	if s.against, err = filepath.Abs(filepath.Join("..", "..", "..", "test", "dist", "distribution.yaml")); err != nil {
		t.Fatal(err)
	}
	s.env = map[string]string{"PWD": t.TempDir(), "AIOPS_HOME": s.p.Home, "AIOPS_KEY_PASSWORD": "test"}
	s.ctl("key", "generate", "author")
	s.ctl("trust", "add", "author.pub", "--ids", "acme/*")
	return s
}

func write(dir string, files map[string]string) error {
	for name, data := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (s *packSite) until(what string, ok func(harness.Snapshot) bool) {
	s.t.Helper()
	if got, held := s.p.Until(time.Minute, ok); !held {
		s.t.Fatalf("timed out waiting for %s: %+v", what, got.State.Rows)
	}
}

func (s *packSite) active(rows ...string) {
	s.t.Helper()
	s.until(fmt.Sprintf("ACTIVE rows %q", rows), func(got harness.Snapshot) bool {
		return got.Running() && !slices.ContainsFunc(rows, func(id string) bool { return got.RowState(id) != "ACTIVE" })
	})
}

type ctlResult struct{ out, errOut string }

// ctl is try for a command that has to pass.
func (s *packSite) ctl(args ...string) ctlResult {
	s.t.Helper()
	code, r := s.try(args...)
	if code != 0 {
		s.t.Fatalf("aiopsctl %q: exit %d, stdout %q; stderr:\n%s", args, code, r.out, r.errOut)
	}
	return r
}

// try runs aiopsctl on the home of the process, with the module table of the test
// distribution.
func (s *packSite) try(args ...string) (int, ctlResult) {
	s.t.Helper()
	d, err := testdist.Distribution()
	if err != nil {
		s.t.Fatal(err)
	}
	var environ []string
	for k, v := range s.env {
		environ = append(environ, k+"="+v)
	}
	var out, errOut bytes.Buffer
	code := aiopsctl.Run(s.t.Context(), args, aiopsctl.Process{In: strings.NewReader(""), Out: &out, Err: &errOut, Environ: environ, Dir: s.env["PWD"], Files: os.DirFS("/")},
		aiopsctl.Distribution{Registry: d.Registry, Signed: d.Signed, Limits: boot.DefaultLimits(), Shipped: d.Shipped, Suites: packSuites})
	return code, ctlResult{out.String(), errOut.String()}
}

// packSuites stand in for the suite of echoers and the echo scenario that the aiopsctl of a
// release embeds, each reporting a pass: the suite runs on example-scoped in its own package.
var packSuites = fstest.MapFS{
	"suites/echoers.test":       packSuite(`{"Name":"echoers","Revision":6,"Halves":["obligations"]}`),
	"suites/scenario-echo.test": packSuite(`{"Name":"echo","Version":"1","Halves":["kernel"]}`),
}

func packSuite(report string) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte("#!/bin/sh\nprintf '%s' '" + report + "' > \"$AIOPS_REPORT\"\n"), Mode: 0o755}
}

// install packs, signs, pushes, gates and installs the pack acme/<name>, whose one row keeps
// is disabled and registers the echoer name.
func (s *packSite) install(name string) {
	s.t.Helper()
	dir := s.env["PWD"]
	defer func() { s.env["PWD"] = dir }()
	s.env["PWD"] = filepath.Join(dir, name)
	if err := write(s.env["PWD"], map[string]string{
		"plugin.yaml": "manifestVersion: \"1.0\"\nid: acme/" + name + "\nversion: 0.1.0\ntitle: Acme pack\nlicense: Apache-2.0\n" +
			"publisher: {id: acme}\nstability: experimental\nscope: [process]\nruntimes: []\nrequires: {definitions: {echoers: [\"0.2\"]}}\n",
		"bundle.yaml":        "- insert:\n    - {id: keeps, plugin: " + scoped.ID + ", roles: [api], enabled: false, config: {name: " + name + "}}\n",
		"fixtures/echo.json": "{}\n",
	}); err != nil {
		s.t.Fatal(err)
	}
	s.ctl("plugin", "pack", "--out", "out")
	s.ctl("plugin", "sign", "--key", filepath.Join(dir, "author.key"), "--out", "out")
	spec := strings.TrimSpace(s.ctl("plugin", "push", s.reg+"/"+name, "--out", "out").out)
	s.ctl("plugin", "gate", spec, "--against", s.against)
	s.ctl("plugin", "install", spec, "--profile", "dev")
}

// row enables or disables the row of a pack in the running process.
func (s *packSite) row(verb, name string) {
	s.t.Helper()
	id := name + ":keeps"
	s.ctl("plugin", verb, id, "--profile", "dev")
	s.until(verb+" of "+id, func(got harness.Snapshot) bool { return (got.RowState(id) == "ACTIVE") == (verb == "enable") })
}

// ask has the caller send msg to each echoer, and holds their replies to want.
func (s *packSite) ask(what, msg string, want map[string]string) {
	s.t.Helper()
	control := filepath.Join(s.p.RunDir(), caller.Control)
	if err := os.WriteFile(control+".tmp", []byte(msg), 0o600); err != nil {
		s.t.Fatal(err)
	}
	if err := os.Rename(control+".tmp", control); err != nil {
		s.t.Fatal(err)
	}
	var out caller.Outcome
	s.until("the answers to "+msg, func(harness.Snapshot) bool {
		out = caller.Outcome{} // a map keeps the names of an older file
		return s.p.ReadJSON(caller.Result, &out) && out.Request == fmt.Sprintf("%x", sha256.Sum256([]byte(msg)))
	})
	got := map[string]string{}
	for name, r := range out.Echoers {
		if got[name] = r.Reply; r.Error != "" {
			got[name] = "error: " + r.Error
		}
	}
	if fmt.Sprint(got) != fmt.Sprint(want) { // which prints a map in the order of its keys
		s.t.Errorf("%s the rows answer %q, want %q", what, got, want)
	}
}

func (s *packSite) put(v, name string) {
	s.t.Helper()
	s.ask("to a put", "put "+v, map[string]string{name: name + ": put " + v})
}

func (s *packSite) get(what string, want map[string]scoped.Values) {
	s.t.Helper()
	s.gets++ // a message that differs from the last, or the caller does not send it
	msg, replies := fmt.Sprintf("get %d", s.gets), map[string]string{}
	for name, v := range want {
		replies[name] = v.Reply(name, msg)
	}
	s.ask(what, msg, replies)
}

// holds asks the stores themselves, and not the process, what they keep of the packs of run:
// one entry, one secret and one object of each scope, and no other.
func (s *packSite) holds(what, run string, scopes ...string) {
	s.t.Helper()
	var objects []string
	for i, scope := range scopes {
		scopes[i], objects = scope+" "+scoped.Name, append(objects, "aiops/default/"+scope+"/"+scoped.Name)
	}
	for _, c := range []struct{ store, query string }{
		{"kv", `SELECT scope || ' ' || key FROM kv_postgres.entries ORDER BY 1`},
		{"secrets", `SELECT scope || ' ' || name FROM secrets.secret ORDER BY 1`},
	} {
		if got, err := smokeboot.Column(s.t.Context(), s.db, c.query); err != nil || !slices.Equal(got, scopes) {
			s.t.Errorf("%s: %s holds %q, %v; want %q", what, c.store, got, err, scopes)
		}
	}
	got, err := listObjects(s.t.Context(), s.s3, "aiops/default/acme/")
	got = slices.DeleteFunc(got, func(k string) bool { return !strings.Contains(k, run) }) // of another run on this store
	if err != nil || !slices.Equal(got, objects) {
		s.t.Errorf("%s: the bucket holds %q, %v; want %q", what, got, err, objects)
	}
}

// listObjects lists the first thousand names under prefix in the bucket of the test store
// http://<key id>:<secret>@<host>:<port>/<bucket>, with a request of its own (Signature
// Version 4), since no code of blob-s3 may say what blob-s3 wrote.
func listObjects(ctx context.Context, store *url.URL, prefix string) ([]string, error) {
	at := time.Now().UTC().Format("20060102T150405Z")
	query := "list-type=2&max-keys=1000&prefix=" + url.QueryEscape(prefix)
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, store.Scheme+"://"+store.Host+store.Path+"?"+query, nil)
	if err != nil {
		return nil, err
	}
	const names = "host;x-amz-content-sha256;x-amz-date"
	body := fmt.Sprintf("%x", sha256.Sum256(nil))
	canon := "GET\n" + store.Path + "\n" + query + "\nhost:" + store.Host + "\nx-amz-content-sha256:" + body + "\nx-amz-date:" + at + "\n\n" + names + "\n" + body
	secret, _ := store.User.Password()
	scope, key := at[:8]+"/us-east-1/s3/aws4_request", []byte("AWS4"+secret)
	for _, part := range append(strings.Split(scope, "/"), fmt.Sprintf("AWS4-HMAC-SHA256\n%s\n%s\n%x", at, scope, sha256.Sum256([]byte(canon)))) {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(part))
		key = h.Sum(nil)
	}
	r.Header.Set("x-amz-date", at)
	r.Header.Set("x-amz-content-sha256", body)
	r.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s,SignedHeaders=%s,Signature=%x", store.User.Username(), scope, names, key))
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK || !bytes.Contains(b, []byte("<ListBucketResult")) {
		return nil, fmt.Errorf("the list of the bucket: %s, %v", resp.Status, err)
	}
	var out []string
	for _, m := range regexp.MustCompile(`<Key>([^<]*)</Key>`).FindAllSubmatch(b, -1) {
		out = append(out, string(m[1]))
	}
	return out, nil
}
