// SPDX-License-Identifier: Apache-2.0

package independence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/aiopsctl"
	"github.com/mutex-solutions/aiops-platform/internal/authoring"
	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/agentrun/agentsite"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/internal/proc"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

func TestMain(m *testing.M) {
	code := m.Run()
	if built.dir != "" {
		_ = os.RemoveAll(built.dir)
	}
	os.Exit(code)
}

// built holds the programs that the tests start, each built once: the server of the release and the remote
// reference harness.
var built struct {
	sync.Mutex
	dir string
}

func program(t *testing.T, pkg string) string {
	t.Helper()
	built.Lock()
	defer built.Unlock()
	if built.dir == "" {
		dir, err := os.MkdirTemp("", "aiops-independence-")
		if err != nil {
			t.Fatal(err)
		}
		built.dir = dir
	}
	bin := filepath.Join(built.dir, filepath.Base(pkg))
	if _, err := os.Stat(bin); err == nil {
		return bin
	}
	cmd := exec.Command("go", slices.Concat([]string{"build"}, plugingen.BuildFlags, []string{"-o", bin, "./" + pkg})...)
	cmd.Dir = agentsite.Repo()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build of %s: %v\n%s", pkg, err, out)
	}
	return bin
}

// site is a customer's site on the release binary and a shipped profile, with PostgreSQL and an object store,
// and an operator who works on it with the aiopsctl of the release.
type site struct {
	*testing.T
	*harness.Proc
	name   string // of the profile
	db     *sqlfake.Bundle
	people *harness.Operators
	model  *agentsite.Model
	work   string // the working directory of the operator
	reg    *ocitest.Registry
}

// stores are the database and the object store of the test, which skips without them.
func stores(t *testing.T) (dsn, s3 string) {
	t.Helper()
	if testing.Short() {
		t.Skip(harness.SkipMessage)
	}
	dsn, s3 = os.Getenv("AIOPS_TEST_DSN"), os.Getenv("AIOPS_TEST_S3")
	if dsn == "" || s3 == "" {
		t.Skip("AIOPS_TEST_DSN or AIOPS_TEST_S3 is unset: a shipped profile runs on the real stores")
	}
	return dsn, s3
}

// start boots the profile name, with the bundles of p in place of the shipped ones where it lists some.
func start(t *testing.T, name string, p profile) *site {
	t.Helper()
	_, s3 := stores(t)
	s := &site{T: t, name: name, db: sqlfake.New(t), people: harness.NewOperators(t), model: agentsite.NewModel(t), work: t.TempDir()}
	s.must(smokeboot.ApplyBootstrap(t.Context(), s.db.DSN, s.db.RolePrefix))
	files, err := smokeboot.Refs(s.db.DSN, s.db.RolePrefix, s3)
	s.must(err)
	refs := t.TempDir()
	for file, data := range files {
		s.must(os.WriteFile(filepath.Join(refs, file), data, 0o600))
	}
	layer := fmt.Sprintf(`- {id: sql-postgres, config: {dsn: "${file:sql-runtime-dsn}", rolePrefix: %[1]s}}
- {id: sql-platform, config: {platformDsn: "${file:sql-platform-dsn}", migrationDsn: "${file:sql-migration-dsn}", roleAdminDsn: "${file:sql-role-admin-dsn}", rolePrefix: %[1]s}}
- {id: durable, config: {rolePrefix: %[1]s}}
- {id: tenant-lifecycle, config: {tenants: [default]}}
- {id: tenant-directory, config: {admins: [{subject: %[2]q, role: operator}]}}
- id: llm-gateway
  config:
    models: [{alias: default, provider: scripted, model: scripted, price: {inputPerMillion: "0", cachedInputPerMillion: "0", outputPerMillion: "0"}, contextTokens: 32768, outputTokens: 4096}]
- insert:
%[3]s    - {id: model, plugin: aiops/llm-provider-openai-compatible, roles: [api, worker], config: {name: scripted, baseURL: %[4]q}}
%[5]s`, s.db.RolePrefix, s.people.Subject("default", "ann"), s.people.Rows("[edge, api, worker]", "default"), s.model.URL, smokeboot.AnyPorts)
	if len(p.Bundles) == 0 {
		p = load(t).profile(t, name)
	}
	if slices.Contains(p.Bundles, "aiops-stack") { // whose stores are away: test/telemetry has a site with them
		layer += fmt.Sprintf("- {id: gateway-renderer, config: {dir: %q}}\n- {id: stack-provisioning, enabled: false}\n", t.TempDir())
	}
	_, signed, _, err := dist.Load()
	s.must(err)
	s.Proc, err = harness.Start(t, program(t, "cmd/aiops"), harness.Options{Profile: name, Signed: signed, Context: t.Context(), Limits: harness.ReleaseLimits, RefsDir: refs,
		Install: func(home string) error {
			dir := filepath.Join(home, "profiles", name)
			return errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, "profile.yaml"), []byte("bundles: ["+strings.Join(p.Bundles, ", ")+"]\n"), 0o600),
				os.WriteFile(filepath.Join(dir, "aiops.patch.yml"), []byte(layer), 0o600))
		}})
	s.must(err)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the output of the process:\n%s", s.Output())
		}
		s.Release()
	})
	return s
}

func (s *site) must(errs ...error) {
	s.Helper()
	if err := errors.Join(errs...); err != nil {
		s.Fatal(err)
	}
}

// states waits until the process is ready with every row that is on ACTIVE, but for those of waiting, which
// have to be PENDING.
func (s *site) states(waiting ...string) {
	s.Helper()
	var wrong []string
	got, ok := s.Until(time.Minute, func(got harness.Snapshot) bool {
		wrong = nil
		seen := map[string]bool{}
		for _, r := range got.Status.Rows {
			seen[r.ID] = true
			if want := map[bool]string{true: "PENDING", false: "ACTIVE"}[slices.Contains(waiting, r.ID)]; r.State != want {
				wrong = append(wrong, fmt.Sprintf("%s is %s and waits for %q, want %s", r.ID, r.State, r.WaitsFor, want))
			}
		}
		for _, id := range waiting {
			if !seen[id] {
				wrong = append(wrong, id+" is no row")
			}
		}
		return got.Running() && got.Status.Ready && len(wrong) == 0
	})
	if !ok {
		s.Fatalf("the site is %s, ready: %t, and of its %d rows\n%s", got.Status.Phase, got.Status.Ready, len(got.Status.Rows), strings.Join(wrong, "\n"))
	}
}

// ends stops the process, which has to end well.
func (s *site) ends() {
	s.Helper()
	if code := s.Stop(30 * time.Second); code != 0 {
		s.Errorf("the process ends with %d", code)
	}
}

// does runs aiopsctl as the operator does, on the home of the site, and returns what it printed.
func (s *site) does(args ...string) string {
	s.Helper()
	code, out, says := s.runs(args...)
	if code != 0 {
		s.Fatalf("aiopsctl %q ends with %d: %s\n%s", args, code, says, out)
	}
	return out
}

// noUnits are the tools of aiopsctl on a host where it reaches no container runtime, as inside a container: an
// instance of these cases is a process of the test and no unit, whatever runtime this host has.
type noUnits struct{ launch.Tools }

func (noUnits) Unit(context.Context, launch.UnitRequest) (launch.UnitReport, error) {
	return launch.UnitReport{}, launch.ErrNotCarried
}

func (s *site) runs(args ...string) (int, string, string) {
	s.Helper()
	reg, signed, limits, err := dist.Load()
	s.must(err)
	var out, says strings.Builder
	tools := authoring.New()
	tools.Signed, tools.Progress = signed, &says
	code := aiopsctl.Run(s.Context(), args, aiopsctl.Process{In: strings.NewReader(""), Out: &out, Err: &says, Dir: s.work, Files: os.DirFS("/"),
		Environ: []string{"HOME=" + s.Home, "AIOPS_HOME=" + s.Home, "PWD=" + s.work, "AIOPS_KEY_PASSWORD=a throwaway password"}},
		aiopsctl.Distribution{Registry: reg, Signed: signed, Limits: limits, Shipped: dist.Shipped(), Tools: noUnits{tools}})
	s.Logf("aiopsctl %s: %s", strings.Join(args, " "), strings.TrimSpace(says.String()))
	return code, strings.TrimSpace(out.String()), says.String()
}

// edits replaces old by text in the layer of the profile, or puts text behind it where old is empty, as the
// operator does with an editor. What runs is as before until an aiopsctl plugin enable submits the layers.
func (s *site) edits(old, text string) {
	s.Helper()
	file := filepath.Join(s.Home, "profiles", s.name, "aiops.patch.yml")
	b, err := os.ReadFile(file)
	s.must(err)
	is := string(b) + text
	if old != "" {
		if strings.Count(string(b), old) != 1 {
			s.Fatalf("the layer does not have %q once:\n%s", old, b)
		}
		is = strings.Replace(string(b), old, text, 1)
	}
	s.must(os.WriteFile(file, []byte(is), 0o600))
}

// installs has the operator install the remote plugin of the directory dir, whose bundle is beside its
// plugin.yaml: its author signs and pushes it, the operator trusts the author for that id and for remote code,
// and the running process takes it from the registry. The statement of its suite says definitions.
//
// Two things stand in for a container runtime, which no test of this package has: the artifact is packed by
// the helper of the test homes, since plugin pack builds an image, and where aiopsctl plugin start would run
// that image the process runs beside the server, as the unit runs it, with the credential that the install
// made. make s2b-exit has both on containers.
func (s *site) installs(id, dir, definitions string, run func(env []string) *exec.Cmd) {
	s.Helper()
	if s.reg == nil {
		s.reg = ocitest.New(s.T, ocitest.Options{})
		s.does("key", "generate", "author")
	}
	manifest, err := os.ReadFile(filepath.Join(dir, "plugin.yaml"))
	s.must(err)
	bundle, err := os.ReadFile(filepath.Join(dir, "bundle.yaml"))
	s.must(err)
	_, name, _ := strings.Cut(id, "/")
	s.must(trusted.RemoteLayout(filepath.Join(s.work, name), trusted.Artifact{Manifest: manifest, Bundle: bundle, Definitions: definitions}))
	s.does("plugin", "sign", "--key", "author.key", "--out", name)
	spec := s.does("plugin", "push", s.reg.Host+"/"+id, "--out", name)
	s.does("trust", "add", "author.pub", "--ids", id, "--runtimes", "remote")
	s.does("plugin", "install", spec, "--profile", s.name)

	creds := filepath.Join(s.Home, "remote", "instances", filepath.FromSlash(id))
	cert, err := os.ReadFile(filepath.Join(creds, "cert.pem"))
	s.must(err)
	for range 3 { // another process may take the port meanwhile
		l, err := net.Listen("tcp", "127.0.0.1:0")
		s.must(err, l.Close())
		addr := l.Addr().String()
		var out strings.Builder
		cmd := run(append(os.Environ(), "AIOPS_REMOTE_LISTEN="+addr, "AIOPS_REMOTE_CREDENTIALS="+creds))
		cmd.Stdout, cmd.Stderr = &out, &out
		child, err := proc.Start(cmd)
		s.must(err)
		s.Cleanup(func() {
			_ = cmd.Process.Signal(syscall.SIGTERM)
			select {
			case <-child.Done():
			case <-time.After(20 * time.Second):
				child.Kill()
				<-child.Done()
				s.Errorf("the instance of %s does not end", id)
			}
			if s.Failed() {
				s.Logf("the output of the instance of %s:\n%s", id, out.String())
			}
		})
		if child.Listening(addr, cert, 20*time.Second) {
			s.reaches(id, addr)
			return
		}
	}
	s.Fatalf("the instance of %s does not listen", id)
}

// reaches has the endpoint table of the site say addr for id, where the unit has the name of its container.
func (s *site) reaches(id, addr string) {
	s.Helper()
	file := filepath.Join(s.Home, "remote", "sidecars.json")
	b, err := os.ReadFile(file)
	s.must(err)
	var table struct {
		TableVersion int              `json:"tableVersion"`
		Endpoints    []map[string]any `json:"endpoints"`
	}
	s.must(json.Unmarshal(b, &table))
	i := slices.IndexFunc(table.Endpoints, func(e map[string]any) bool { return e["name"] == id })
	if i < 0 {
		s.Fatalf("the install of %s wrote no endpoint: %s", id, b)
	}
	table.Endpoints[i]["address"] = addr
	b, err = json.Marshal(table)
	s.must(err, os.WriteFile(file, b, 0o600))
}

// asks has ann ask the agent of a pillar the question, which answers once the run has ended.
func (s *site) asks(pillar string) (r run) {
	s.Helper()
	body, err := json.Marshal(map[string]string{"question": question, "pillar": pillar})
	s.must(err)
	code, text := s.people.At(s.Proc, "default", "ann").Ask("POST /v1/ask", string(body))
	if code != 200 {
		s.Fatalf("the question is answered with %d %s", code, text)
	}
	for event := range strings.SplitSeq(text, "\n\n") {
		kind, data, _ := strings.Cut(strings.TrimPrefix(event, "event: "), "\ndata: ")
		switch kind {
		case "run":
			var is struct{ Run string }
			s.must(json.Unmarshal([]byte(data), &is))
			r.id = is.Run
		case "step":
			var w harnesses.Written
			s.must(json.Unmarshal([]byte(data), &w))
			if w.ToolResult != nil {
				r.results = append(r.results, w.ToolResult.Tool+": "+w.ToolResult.Body)
			}
		case "end":
			s.must(json.Unmarshal([]byte(data), &r.Result))
		}
	}
	if r.Answer != nil {
		r.text = r.Answer.Text
	}
	return r
}

// run is a question as it was answered.
type run struct {
	harnesses.Result
	id, text string
	results  []string // of its tools, each "<tool>: <body>"
}

func (s *site) column(query string) []string {
	s.Helper()
	got, err := smokeboot.Column(s.Context(), s.db, query)
	s.must(err)
	return got
}
