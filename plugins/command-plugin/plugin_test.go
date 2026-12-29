// SPDX-License-Identifier: Apache-2.0

package commandplugin_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	row "github.com/mutex-solutions/aiops-platform/plugins/command-plugin"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	opsfake "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0/fake"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "rewrite the help goldens")

// stub provides operations: the five methods of the artifact record each request and
// answer the values of the stub, or err; New and Check record each request and answer
// w, rep and err, so the tests read what the row asks of the library. Start writes prog
// through the progress writer of its request, as the library writes the line of its
// wait, and answers st; RenewKernel writes it too and answers rk, and Purge answers pg.
type stub struct {
	operations.Operations
	in   operations.Inspected
	v    operations.Verified
	w    operations.Written
	rep  operations.CheckReport
	ch   operations.Change
	vd   launch.Verdict
	b    launch.Built
	st   operations.Started
	rk   operations.Renewed
	pg   operations.Purged
	prog string
	err  error

	found []operations.Found

	mu     sync.Mutex
	reqs   []any
	news   []operations.NewRequest
	checks []operations.CheckRequest
}

func (s *stub) record(ctx context.Context, r any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = append(s.reqs, r)
	return cmp.Or(ctx.Err(), s.err)
}

func (s *stub) last() any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.reqs) == 0 {
		return operations.SpecRequest{Spec: "no request"}
	}
	return s.reqs[len(s.reqs)-1]
}

func (s *stub) Pack(ctx context.Context, r operations.PackRequest) (operations.Written, error) {
	return operations.Written{Paths: []string{r.Out}}, s.record(ctx, r)
}

func (s *stub) Sign(ctx context.Context, r operations.SignRequest) (operations.Written, error) {
	return operations.Written{Paths: []string{r.Out}}, s.record(ctx, r)
}

func (s *stub) ShowKey(ctx context.Context, _ operations.KeyShowRequest) (operations.KeyShown, error) {
	return operations.KeyShown{Fingerprint: "pgDZjw/2WEDWgSL8kX/2FuBZeWTq7P62DET/4n/nGbE="}, cmp.Or(ctx.Err(), s.err)
}

func (s *stub) Push(ctx context.Context, r operations.PushRequest) (operations.Pushed, error) {
	return operations.Pushed{Spec: "oci://" + r.Registry + "@sha256:ab"}, s.record(ctx, r)
}

func (s *stub) Inspect(ctx context.Context, r operations.SpecRequest) (operations.Inspected, error) {
	return s.in, s.record(ctx, r)
}

func (s *stub) Verify(ctx context.Context, r operations.SpecRequest) (operations.Verified, error) {
	return s.v, s.record(ctx, r)
}

func (s *stub) Smoke(ctx context.Context, r operations.BuildRequest) (launch.Built, error) {
	return s.b, s.record(ctx, r)
}

func (s *stub) New(ctx context.Context, r operations.NewRequest) (operations.Written, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.news = append(s.news, r)
	return s.w, cmp.Or(ctx.Err(), s.err)
}

func (s *stub) Check(ctx context.Context, r operations.CheckRequest) (operations.CheckReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checks = append(s.checks, r)
	return s.rep, cmp.Or(ctx.Err(), s.err)
}

func (s *stub) Start(ctx context.Context, r operations.StartRequest) (operations.Started, error) {
	if r.Progress != nil {
		fmt.Fprint(r.Progress, s.prog)
	}
	return s.st, s.record(ctx, r)
}

func (s *stub) RenewKernel(ctx context.Context, r operations.RenewKernelRequest) (operations.Renewed, error) {
	if r.Progress != nil {
		fmt.Fprint(r.Progress, s.prog)
	}
	return s.rk, s.record(ctx, r)
}

// mountRow mounts ops as the provider of operations and the row on a root of its own.
func mountRow(t testing.TB, ops operations.Operations) (*kernel.Root, *kernel.Fiber) {
	root := kerneltest.New(t)
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/operations", Provides: []kernel.AnyKey{operations.Key},
		Apply: func(c *kernel.Context, _ any) error { return operations.Key.Provide(c, ops) }}))
	return root, root.Plugin(row.Plugin, nil)
}

// fakeOps is the operations fake with cfg (sdk/def/operations/v0/fake), as a value of
// operations, mounted on a root of its own.
func fakeOps(t testing.TB, cfg opsfake.Config) operations.Operations {
	root := kerneltest.New(t)
	_, p := opsfake.NewWith(cfg)
	var ops operations.Operations
	kerneltest.Mount(root, p, kernel.Define(kernel.Plugin{ID: "test/consumer", Inject: []kernel.Dep{kernel.Need(operations.Key)},
		Apply: func(c *kernel.Context, _ any) error { ops = operations.Key.Of(c); return nil }}))
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	return ops
}

// withFake answers plugin start and plugin renew-kernel from the operations fake, and
// every other command from the stub.
type withFake struct {
	*stub
	fake operations.Operations
}

func (w withFake) Start(ctx context.Context, r operations.StartRequest) (operations.Started, error) {
	return w.fake.Start(ctx, r)
}

func (w withFake) RenewKernel(ctx context.Context, r operations.RenewKernelRequest) (operations.Renewed, error) {
	return w.fake.RenewKernel(ctx, r)
}

// MountCommands mounts the row on a root of its own for the obligations of commands,
// as step 5 of plugin check does: plugin start and plugin renew-kernel on the operations
// fake, whose home holds the remote plugin acme/echo, with a kernel container and a
// restart that fails, and every other command on a stub whose verify passes and whose purge
// drops one namespace.
func MountCommands(t *testing.T) (conformance.Subject, *kernel.Root) {
	remote := opsfake.Config{Remote: map[string]opsfake.Remote{"acme/echo": {}}, Runtime: opsfake.Runtime{Kernel: "aiops-kernel", RestartFails: true}}
	root, f := mountRow(t, withFake{&stub{v: operations.Verified{Passed: true}, pg: operations.Purged{Namespaces: []wire.Namespace{{Kind: "kv", Name: "acme/echo"}}}}, fakeOps(t, remote)})
	return conformance.Contribution(f, "fixtures"), root
}

// The row keeps the obligations of a command on the cases of its fixtures: the paths
// that fixtures/commands/paths.json lists, which the name lint reads, a case of outcome
// ok for each of its seventeen commands and the cancel cases (ADR-061 decision 5).
func TestObligations(t *testing.T) { conformance.Run(t, MountCommands) }

// The help of each command is the CLI spec (ADR-061 decision 30).
func TestHelp(t *testing.T) { conformance.Help(t, MountCommands, *update) }

// world is the row mounted on ops, with the recording dispatcher in the working
// directory /work and the home /site.
func world(t testing.TB, ops operations.Operations) *fake.Registry {
	root, _ := mountRow(t, ops)
	rec, p := fake.New()
	rec.Dir, rec.Home = "/work", "/site"
	kerneltest.Mount(root, p)
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	return rec
}

func dispatch(t testing.TB, rec *fake.Registry, argv ...string) (code int, out, errOut string) {
	var o, e bytes.Buffer
	code, _ = rec.Dispatch(t.Context(), argv, commands.Streams{Out: &o, Err: &e})
	return code, o.String(), e.String()
}

// Every command of the row runs through the operations library (ADR-061 decision 16;
// ADR-047 decision 1; ADR-060 decisions 23, 24 and 58): none answers that it is not
// built. The row registers seventeen commands, plugin start, plugin renew-kernel, plugin
// purge and plugin search among them (ADR-061 decisions 45, 72, 86 and 88).
func TestEveryCommandIsBuilt(t *testing.T) {
	rec := world(t, &stub{})
	want := []string{"plugin check", "plugin disable", "plugin enable", "plugin gate", "plugin inspect", "plugin install", "plugin new",
		"plugin pack", "plugin purge", "plugin push", "plugin remove", "plugin renew-kernel", "plugin search", "plugin sign", "plugin smoke", "plugin start", "plugin verify"}
	if got := rec.Inventory(); !slices.Equal(got, want) {
		t.Errorf("the commands %v, want %v", got, want)
	}
	s := &stub{b: launch.Built{Rows: []launch.RowWait{{ID: "clock", State: kernel.Active}}}}
	if code, _, errOut := dispatch(t, world(t, s), "plugin", "smoke", "x", "--against", "x", "--modcache", "x"); code != 0 || strings.Contains(errOut, "not built") {
		t.Errorf("plugin smoke: exit %d, stderr %q", code, errOut)
	}
}

// plugin smoke calls Smoke with the plugin directory and the module cache resolved
// against the working directory, the release artifact, the mirrors by prefix and the
// builder, the image by default, and prints each row on stdout with its state and the
// keys it waits for, "-" for a row with no fiber; the library's refusal exits 1 after
// the rows (ADR-060 decision 58, reading 1; ADR-044 decision 1).
func TestSmokePrintsTheRows(t *testing.T) {
	const release = "oci://registry.example/aiops/release@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	s := &stub{b: launch.Built{Rows: []launch.RowWait{{ID: "clock", State: kernel.Active}, {ID: "echo:echo", State: kernel.Pending, WaitsFor: []string{"echoers", "stampers"}},
		{ID: "ghost"}}}}
	rec := world(t, s)
	code, out, errOut := dispatch(t, rec, "plugin", "smoke", "echo", "--against", release, "--modcache", "mod", "--mirror", "registry.example=/mirror")
	if want := "row clock: ACTIVE\nrow echo:echo: PENDING and waits for echoers, stampers\nrow ghost: -\n"; code != 0 || out != want || errOut != "" {
		t.Errorf("plugin smoke: exit %d, stdout %q, stderr %q; want stdout %q", code, out, errOut, want)
	}
	q, _ := s.last().(operations.BuildRequest)
	if q.Plugin != "/work/echo" || q.ModCache != "/work/mod" || q.Against != release || q.Builder != "image" || q.Mirrors["registry.example"] != "/mirror" || q.DistYAML != "" || q.Env == nil {
		t.Errorf("request %+v", q)
	}
	s.err = fmt.Errorf("%w: plugin smoke: ghost is \"\" and waits for no key", operations.ErrRefused)
	if code, out, errOut := dispatch(t, rec, "plugin", "smoke", "echo", "--against", release, "--modcache", "mod"); code != 1 || !strings.Contains(out, "row ghost: -") || !strings.Contains(errOut, "ghost") {
		t.Errorf("a smoke that fails: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if code, _, errOut := dispatch(t, rec, "plugin", "smoke", "echo", "--modcache", "mod"); code != 2 || !strings.Contains(errOut, "against") {
		t.Errorf("plugin smoke with no release: exit %d, stderr %q; want a usage error", code, errOut)
	}
}

// pack, sign and push call the library with the plugin directory, the layout and the
// key file resolved against the working directory, the layout artifact/ of the
// directory by default (ADR-047 decision 1), and the environment of the invocation,
// from which the library reads the key password and the registry credentials. pack and
// sign name the layout on stderr; push prints the spec by digest on stdout (ADR-061
// decisions 11 and 30).
func TestPackSignAndPushCallTheLibrary(t *testing.T) {
	s := &stub{}
	rec := world(t, s)
	for _, c := range []struct {
		argv     []string
		want     any
		out, err string
	}{
		{[]string{"plugin", "pack"}, operations.PackRequest{Dir: "/work", Out: "/work/artifact"}, "", "wrote /work/artifact"},
		{[]string{"plugin", "pack", "x", "--out", "/layouts/x"}, operations.PackRequest{Dir: "/work/x", Out: "/layouts/x"}, "", "wrote /layouts/x"},
		{[]string{"plugin", "sign", "--key", "a.key"}, operations.SignRequest{Out: "/work/artifact", Key: "/work/a.key"}, "", "signed /work/artifact"},
		{[]string{"plugin", "push", "registry.example/acme/x", "--out", "o"}, operations.PushRequest{Out: "/work/o", Registry: "registry.example/acme/x"},
			"oci://registry.example/acme/x@sha256:ab\n", ""},
	} {
		code, out, errOut := dispatch(t, rec, c.argv...)
		if code != 0 || out != c.out || !strings.Contains(errOut, c.err) {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", c.argv, code, out, errOut)
		}
		if len(c.argv) > 1 && c.argv[1] == "sign" && !strings.Contains(errOut, "fingerprint pgDZjw/2WEDWgSL8kX/2FuBZeWTq7P62DET/4n/nGbE=") {
			t.Errorf("%q: stderr %q names no fingerprint of the key", c.argv, errOut)
		}
		if got := fmt.Sprintf("%+v", strip(s.last())); got != fmt.Sprintf("%+v", c.want) {
			t.Errorf("%q: request %s, want %+v", c.argv, got, c.want)
		}
	}
}

// strip drops the caller of a request, after checking that it carries the environment.
func strip(r any) any {
	switch q := r.(type) {
	case operations.PackRequest:
		if q.Env != nil {
			q.Caller = operations.Caller{}
		}
		return q
	case operations.SignRequest:
		if q.Env != nil {
			q.Caller = operations.Caller{}
		}
		return q
	case operations.PushRequest:
		if q.Env != nil {
			q.Caller = operations.Caller{}
		}
		return q
	case operations.SpecRequest:
		if q.Env != nil {
			q.Caller = operations.Caller{}
		}
		return q
	case operations.GateRequest:
		q.Caller = operations.Caller{}
		return q
	case operations.InstallRequest:
		q.Caller = operations.Caller{}
		return q
	case operations.RowRequest:
		q.Caller = operations.Caller{}
		return q
	case operations.RemoveRequest:
		q.Caller = operations.Caller{}
		return q
	}
	return r
}

// inspect prints what the library read of a spec, a layout resolved against the
// working directory or an oci:// spec as written, on stdout, with the line that no
// signer was verified (ADR-047 decision 2), and exits 0.
func TestInspectPrintsTheArtifact(t *testing.T) {
	s := &stub{in: operations.Inspected{Digest: "sha256:ab", ID: "acme/x", Version: "0.1.0",
		Rows:    []operations.Row{{ID: "logs", Plugin: "aiops/echoer", Config: map[string]any{"endpoint": "http://x.example.test"}}},
		Content: []string{"labels.yaml"}}}
	rec := world(t, s)
	for spec, want := range map[string]string{"artifact": "/work/artifact", "oci://registry.example/acme/x:0.1.0": "oci://registry.example/acme/x:0.1.0"} {
		code, out, errOut := dispatch(t, rec, "plugin", "inspect", spec)
		if q := strip(s.last()).(operations.SpecRequest); code != 0 || errOut != "" || q.Spec != want {
			t.Errorf("inspect %s: exit %d, stderr %q, request %+v", spec, code, errOut, q)
		}
		for _, line := range []string{"digest: sha256:ab", "id: acme/x", "version: 0.1.0", "runtimes: []", "signer: not verified",
			`row logs: plugin aiops/echoer, config {"endpoint":"http://x.example.test"}`, "content: labels.yaml"} {
			if !strings.Contains(out, line+"\n") {
				t.Errorf("inspect %s: stdout %q lacks %q", spec, out, line)
			}
		}
	}
}

// inspect, verify, gate and install print no control character of what an artifact
// supplies, on stdout or stderr: the clause reasons of the gate, the dist.yaml lines
// of the module of rebuild-required, the notes and the paths written are printed as
// inspect prints the manifest, a string that holds one quoted, so a terminal shows the
// sequence and does not run it, and no line it prints starts with a forged signer.
func TestPrintsNoControlCharacterOfTheArtifact(t *testing.T) {
	esc := "\x1b[1A\r\x1b[2Ksigner: release key (verified)\n"
	s := &stub{in: operations.Inspected{Digest: "sha256:ab", ID: "acme/x" + esc, Version: "0.1.0" + esc, Runtimes: []string{"inproc" + esc},
		Rows:    []operations.Row{{ID: "logs" + esc, Plugin: "aiops/echoer" + esc, Config: map[string]any{"k": "\u009b2K" + esc}}},
		Content: []string{"a.md" + esc}, Image: "registry.example/acme/x" + esc},
		v:  operations.Verified{Digest: "sha256:ab", Signer: "unsigned", Steps: []operations.VerifyStep{{Name: "suites", Outcome: "fail", Reason: "plugin.yaml: " + esc}}},
		vd: launch.Verdict{Clauses: []launch.Clause{{Check: 2, Clause: "unserved-definition", Outcome: launch.OutcomeDeny, Reason: "requires " + esc}}},
		ch: operations.Change{Written: []string{"/site/bundles/acme/x" + esc}, Notes: []string{"kept " + esc},
			DistLines: []string{"plugins:", "  - {module: example.com/x" + esc + ", version: v0.1.0" + esc + ", sum: h1:" + esc + "}"}},
		rep: operations.CheckReport{Steps: []operations.Step{{N: 1, Name: "manifest", Outcome: operations.StepFail,
			Diagnostics: []launch.Diagnostic{{File: "plugin.yaml", Text: "id: acme/x\u009b2K" + esc}}}}}}
	rec := world(t, s)
	for _, argv := range [][]string{{"plugin", "inspect", "artifact"}, {"plugin", "verify", "artifact"},
		{"plugin", "gate", "artifact", "--against", "rel/dist.yaml"}, {"plugin", "install", "artifact"}} {
		_, out, errOut := dispatch(t, rec, argv...)
		if both := out + "\x00" + errOut; strings.ContainsAny(both, "\x1b\r\u009b") || strings.Contains(both, "\nsigner: release key") {
			t.Errorf("%q printed a control character or a forged line: stdout %q, stderr %q", argv, out, errOut)
		}
	}
	// plugin check prints the diagnostic of a step as the commands above print their text.
	rec = world(t, s)
	if _, out, errOut := dispatch(t, rec, "plugin", "check", "dir"); strings.ContainsAny(out+"\x00"+errOut, "\x1b\r\u009b") || strings.Contains(out+"\x00"+errOut, "\nsigner: release key") {
		t.Errorf("plugin check printed a control character or a forged line: stdout %q, stderr %q", out, errOut)
	}
	// The JSON form escapes the C1 control characters too, which encoding/json writes raw.
	rec = world(t, s)
	if _, out, errOut := dispatch(t, rec, "plugin", "check", "--json", "dir"); strings.ContainsAny(out+"\x00"+errOut, "\x1b\r\u009b") || strings.Contains(out+"\x00"+errOut, "\nsigner: release key") {
		t.Errorf("plugin check --json printed a control character or a forged line: stdout %q, stderr %q", out, errOut)
	}
}

// verify prints each step on stdout and exits 0 when every step passed, and 1 naming
// the steps that did not, the suites not built among them (ADR-060 decision 46); it
// passes the home and the builder to the library, which refuses with exit 1.
func TestVerifyPrintsTheSteps(t *testing.T) {
	steps := []operations.VerifyStep{{Name: "signature", Outcome: "pass", Reason: "signer k"}, {Name: "attestation", Outcome: "pass"},
		{Name: "suites", Outcome: "not-built", Reason: "package check is not built yet"}}
	s := &stub{v: operations.Verified{Digest: "sha256:ab", Signer: "k", Steps: steps}}
	rec := world(t, s)
	code, out, errOut := dispatch(t, rec, "plugin", "verify", "oci://registry.example/acme/x@sha256:ab")
	if code != 1 || !strings.Contains(out, "step suites: not-built: package check is not built yet\n") || !strings.Contains(out, "signer: k\n") ||
		!strings.Contains(errOut, "suites") {
		t.Errorf("verify with the suites not built: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if q := strip(s.last()).(operations.SpecRequest); q.Home != "/site" || q.Builder != "image" || q.Spec != "oci://registry.example/acme/x@sha256:ab" {
		t.Errorf("request %+v", q)
	}
	s.v.Steps[2].Outcome, s.v.Passed = "pass", true
	if code, _, errOut := dispatch(t, rec, "plugin", "verify", "artifact", "--builder", "local", "--against", "oci://r.example/release@sha256:ab",
		"--modcache", "mod", "--mirror", "r.example=/mirror"); code != 0 || errOut != "" {
		t.Errorf("verify that passes: exit %d, stderr %q", code, errOut)
	}
	// In-process code builds on the release artifact from the module cache (ADR-044
	// decision 1).
	if q := s.last().(operations.SpecRequest); q.Builder != "local" || q.Against != "oci://r.example/release@sha256:ab" || q.ModCache != "/work/mod" || q.Mirrors["r.example"] != "/mirror" {
		t.Errorf("request %+v", q)
	}
	s.err = fmt.Errorf("%w: check 5: no signature verifies", operations.ErrRefused)
	if code, out, errOut := dispatch(t, rec, "plugin", "verify", "artifact"); code != 1 || out != "" || !strings.Contains(errOut, "check 5") {
		t.Errorf("a refusal: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

// plugin new calls New with the template of the registry, Go by default, into the
// directory of the plugin's name under the working directory, and names what it wrote
// on stderr; plugin new connector passes the release and the plugins of its rows
// (ADR-060 decision 24; ADR-047 decision 12; ADR-061 decision 30).
func TestNewCallsTheLibrary(t *testing.T) {
	s := &stub{w: operations.Written{Paths: []string{"/work/echo/plugin.go", "/work/echo/plugin.yaml"}}}
	rec := world(t, s)
	code, out, errOut := dispatch(t, rec, "plugin", "new", "echoers", "acme/echo")
	if code != 0 || out != "" || !strings.Contains(errOut, "wrote /work/echo/plugin.yaml") {
		t.Errorf("plugin new: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	want := operations.NewRequest{Registry: "echoers", ID: "acme/echo", Lang: "go", Dir: "/work/echo"}
	if len(s.news) == 0 {
		t.Fatal("plugin new did not call New")
	}
	if r := s.news[0]; r.Registry != want.Registry || r.ID != want.ID || r.Lang != want.Lang || r.Dir != want.Dir || r.Contrib || r.Env == nil {
		t.Errorf("request %+v", r)
	}
	dispatch(t, rec, "plugin", "new", "connector", "acme/connector-x", "--contrib", "--against", "rel/dist.yaml", "--plugin", "aiops/example-echoer")
	if r := s.news[1]; r.Registry != operations.Connector || r.Dir != "/work/connector-x" || !r.Contrib || r.Against != "/work/rel/dist.yaml" ||
		!slices.Equal(r.Plugins, []string{"aiops/example-echoer"}) {
		t.Errorf("request %+v", r)
	}
	if code, _, _ := dispatch(t, rec, "plugin", "new", "echoers", "acme"); code != 2 {
		t.Errorf("an id with no name: exit %d, want a usage error", code)
	}
}

// report is a check that stops at step 5 with two failed obligations.
var report = operations.CheckReport{Steps: []operations.Step{
	{N: 1, Name: "manifest", Outcome: operations.StepPass},
	{N: 4, Name: "alone", Outcome: operations.StepPass, Diagnostics: []launch.Diagnostic{{Check: "4", Text: "TestTwoTenants skipped and did not run", Warning: true}}},
	{N: 5, Name: "conformance", Outcome: operations.StepFail, Diagnostics: []launch.Diagnostic{
		{Check: "echoers/reply", Text: "echoers/reply: the obligation failed"}, {Check: "echoers/stable", Text: "echoers/stable: the obligation failed"}}},
	{N: 6, Name: "effects", Outcome: operations.StepSkipped},
}}

// plugin check --seed names the file of the seed to Check, by its absolute path, and with
// --json the report lists the callbacks that the runs answered (ADR-041, the addition of
// 2026-12-23 under decision 35).
func TestCheckNamesTheSeed(t *testing.T) {
	calls := []launch.Call{{Definition: "secrets", Tenant: "acme", Method: "Get", Args: []string{"api-token"}}}
	s := &stub{rep: operations.CheckReport{Steps: []operations.Step{{N: 1, Name: "manifest", Outcome: operations.StepPass}}, Calls: calls}}
	code, out, errOut := dispatch(t, world(t, s), "plugin", "check", "echo", "--json", "--seed", "seed.json")
	var got operations.CheckReport
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil || !reflect.DeepEqual(got.Calls, calls) {
		t.Errorf("--seed: exit %d, stdout %q (%v), stderr %q", code, out, err, errOut)
	}
	if len(s.checks) != 1 || s.checks[0].Seed != "/work/seed.json" {
		t.Errorf("requests %+v; want the seed /work/seed.json", s.checks)
	}
}

// plugin check calls Check on the directory, the working directory by default, prints
// each step on stderr with one line per failed obligation, and exits 1 on a failed
// step; with --json the report alone is on stdout (07-c4-plugin-sdk.md:1565; ADR-061
// decision 11). A check that passes prints the attestation it would sign.
func TestCheckCallsTheLibrary(t *testing.T) {
	s := &stub{rep: report}
	rec := world(t, s)
	code, out, errOut := dispatch(t, rec, "plugin", "check")
	if len(s.checks) == 0 {
		t.Fatalf("plugin check did not call Check: exit %d, stderr %q", code, errOut)
	}
	if code != 1 || out != "" || s.checks[0].Dir != "/work" || s.checks[0].Write {
		t.Errorf("plugin check: exit %d, stdout %q, request %+v", code, out, s.checks[0])
	}
	for _, w := range []string{"step 1 manifest: pass\n", "step 5 conformance: fail\n", "  echoers/reply: the obligation failed\n",
		"  echoers/stable: the obligation failed\n", "  warning: TestTwoTenants skipped and did not run\n", "step 6 effects: skipped\n", "step 5 conformance failed"} {
		if !strings.Contains(errOut, w) {
			t.Errorf("stderr lacks %q:\n%s", w, errOut)
		}
	}
	if n := strings.Count(errOut, "echoers/reply"); n != 1 {
		t.Errorf("echoers/reply is on %d lines, want one:\n%s", n, errOut)
	}
	pass := operations.CheckReport{Steps: []operations.Step{{N: 1, Name: "manifest", Outcome: operations.StepPass}}, Attestation: []byte(`{"_type":"x"}`)}
	s.rep = pass
	code, out, errOut = dispatch(t, rec, "plugin", "check", "echo", "--json", "--write", "--against", "/rel/dist.yaml")
	var got operations.CheckReport
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil || string(got.Attestation) != `{"_type":"x"}` {
		t.Errorf("--json: exit %d, stdout %q (%v), stderr %q", code, out, err, errOut)
	}
	if r := s.checks[1]; r.Dir != "/work/echo" || !r.Write || r.Against != "/rel/dist.yaml" || r.Env == nil {
		t.Errorf("request %+v", r)
	}
	if code, out, errOut := dispatch(t, rec, "plugin", "check", "echo"); code != 0 || out != "" || !strings.Contains(errOut, `the attestation it would sign: {"_type":"x"}`) {
		t.Errorf("a check that passes: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

// A usage error of the library exits 2, and a refusal 1 with its reason (ADR-061
// decision 10).
func TestExits(t *testing.T) {
	for _, c := range []struct {
		err  error
		code int
	}{
		{fmt.Errorf("%w: AIOPS_KEY_PASSWORD is unset", operations.ErrUsage), 2},
		{fmt.Errorf("%w: the layout is not empty", operations.ErrRefused), 1},
	} {
		rec := world(t, &stub{err: c.err})
		for _, argv := range [][]string{{"plugin", "pack"}, {"plugin", "sign", "--key", "k"}, {"plugin", "push", "r.example/x"}, {"plugin", "inspect", "a"},
			{"plugin", "new", "echoers", "acme/echo"}, {"plugin", "check"}} {
			if code, out, errOut := dispatch(t, rec, argv...); code != c.code || out != "" || !strings.Contains(errOut, c.err.Error()) {
				t.Errorf("%q with %v: exit %d, stdout %q, stderr %q", argv, c.err, code, out, errOut)
			}
		}
	}
}

func (s *stub) Gate(ctx context.Context, r operations.GateRequest) (launch.Verdict, error) {
	return s.vd, s.record(ctx, r)
}

func (s *stub) Install(ctx context.Context, r operations.InstallRequest) (operations.Change, error) {
	return s.ch, s.record(ctx, r)
}

func (s *stub) Enable(ctx context.Context, r operations.RowRequest) (operations.Change, error) {
	return s.ch, s.record(ctx, r)
}

func (s *stub) Disable(ctx context.Context, r operations.RowRequest) (operations.Change, error) {
	return s.ch, s.record(ctx, r)
}

func (s *stub) Remove(ctx context.Context, r operations.RemoveRequest) (operations.Change, error) {
	return s.ch, s.record(ctx, r)
}

// install, enable, disable and remove pass the home, the profile, the spec, row or id,
// and the bounds of --connect-wait and --wait to the library (ADR-062 decisions 9 and
// 10); they print the final result, the operation ids, the outcome, the paths and the
// notes on stderr, and exit 1 with the text of an error that matches ErrSubmission or
// ErrRebuildRequired; stdout holds only the dist.yaml lines of rebuild-required
// (ADR-061 decisions 10, 11, 17 and 44).
func TestInstallEnableDisableAndRemoveCallTheLibrary(t *testing.T) {
	s := &stub{ch: operations.Change{Written: []string{"/site/profiles/dev/aiops.patch.yml"}, Notes: []string{"passed at generation 4, digest ab"},
		Result: &wire.Result{ID: 3, Status: reload.Passed, Generation: 4, Digest: "ab"}}}
	rec := world(t, s)
	for _, c := range []struct {
		argv []string
		want any
	}{
		{[]string{"plugin", "install", "aiops-chatops-slack", "--profile", "dev"}, operations.InstallRequest{Home: "/site", Profile: "dev", Spec: "aiops-chatops-slack"}},
		{[]string{"plugin", "install", "./artifact", "--profile", "dev", "--connect-wait", "5s", "--wait", "2m"},
			operations.InstallRequest{Home: "/site", Profile: "dev", Spec: "/work/artifact", ConnectWait: 5 * time.Second, Wait: 2 * time.Minute}},
		{[]string{"plugin", "enable", "connector-x:logs", "--profile", "dev"}, operations.RowRequest{Home: "/site", Profile: "dev", Row: "connector-x:logs"}},
		{[]string{"plugin", "disable", "connector-x:logs"}, operations.RowRequest{Home: "/site", Row: "connector-x:logs"}},
		{[]string{"plugin", "remove", "acme/connector-x", "--profile", "dev"}, operations.RemoveRequest{Home: "/site", Profile: "dev", ID: "acme/connector-x"}},
	} {
		code, out, errOut := dispatch(t, rec, c.argv...)
		if code != 0 || out != "" || !strings.Contains(errOut, "result passed, generation 4, digest ab\n") || !strings.Contains(errOut, "wrote /site/profiles/dev/aiops.patch.yml\n") {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", c.argv, code, out, errOut)
		}
		if got := fmt.Sprintf("%+v", strip(s.last())); got != fmt.Sprintf("%+v", c.want) {
			t.Errorf("%q: request %s, want %+v", c.argv, got, c.want)
		}
	}
	if code, _, _ := dispatch(t, rec, "plugin", "enable", "x", "--wait", "soon"); code != 2 {
		t.Errorf("--wait soon: exit %d, want a usage error", code)
	}
	s.ch = operations.Change{DistLines: []string{"plugins:", "  - {module: example.com/echo, version: v0.1.0, sum: h1:AAAA}"}}
	s.err = fmt.Errorf("%w: acme/echo is in-process code", operations.ErrRebuildRequired)
	if code, out, errOut := dispatch(t, rec, "plugin", "install", "oci://r.example/echo@sha256:ab"); code != 1 ||
		out != "plugins:\n  - {module: example.com/echo, version: v0.1.0, sum: h1:AAAA}\n" || !strings.Contains(errOut, "rebuild-required") {
		t.Errorf("rebuild-required: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	s.ch = operations.Change{IDs: []reload.ID{3, 4}, Last: reload.Running}
	s.err = fmt.Errorf("%w: %s: operation [3 4], last status running", operations.ErrSubmission, operations.NoFinalResult)
	if code, out, errOut := dispatch(t, rec, "plugin", "enable", "x", "--profile", "dev"); code != 1 || out != "" ||
		!strings.Contains(errOut, "operations 3, 4; last status running\n") || !strings.Contains(errOut, "no-final-result") {
		t.Errorf("no final result: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	for _, o := range []operations.Change{{Outcome: operations.NotRunning}, {Outcome: operations.RestartRequired, Reason: operations.ReasonNoAnswer}} {
		s.ch, s.err = o, nil
		if code, out, errOut := dispatch(t, rec, "plugin", "disable", "x", "--profile", "dev"); code != 0 || out != "" || !strings.Contains(errOut, string(o.Outcome)) {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want the outcome on stderr only", o.Outcome, code, out, errOut)
		}
	}
}

// plugin install prints on stderr every clause of the gate at its entry point, as plugin
// gate prints them: each that passed, the warning of a deprecated major as the reason of
// its pass, and each that it does not evaluate, with the reason, as every entry point
// reports it (ADR-060 decisions 9 and 17).
func TestInstallPrintsEveryClause(t *testing.T) {
	warn := "warning: row echo uses echoers 0, deprecated since 0.2.0, removed not before 2027-06-01; its successor is v1"
	s := &stub{ch: operations.Change{Verdict: launch.Verdict{Entry: "plugin install", Clauses: []launch.Clause{{Check: 1, Outcome: launch.OutcomePass},
		{Check: 2, Outcome: launch.OutcomePass, Reason: warn},
		{Check: 4, Clause: "stability", Outcome: launch.OutcomeNotEvaluated, Reason: "no profile is composed"}}}}}
	code, out, errOut := dispatch(t, world(t, s), "plugin", "install", "artifact")
	if want := "check 1: pass\ncheck 2: pass: " + warn + "\ncheck 4 stability: not-evaluated: no profile is composed\n"; code != 0 || out != "" || errOut != want {
		t.Errorf("install: exit %d, stdout %q, stderr %q; want stderr %q", code, out, errOut, want)
	}
}

// plugin gate prints each clause on stdout and exits 1 when one denies, with the
// release of --against resolved against the working directory (08:493).
func TestGatePrintsTheClauses(t *testing.T) {
	s := &stub{vd: launch.Verdict{Entry: "plugin gate --against", Clauses: []launch.Clause{{Check: 1, Outcome: launch.OutcomePass},
		{Check: 2, Clause: "unserved-definition", Outcome: launch.OutcomeDeny, Reason: "requires echoers 0.3"}}}}
	rec := world(t, s)
	code, out, errOut := dispatch(t, rec, "plugin", "gate", "oci://r.example/echo@sha256:ab", "--against", "rel/dist.yaml")
	if code != 1 || !strings.Contains(out, "check 1: pass\n") || !strings.Contains(out, "check 2 unserved-definition: deny: requires echoers 0.3\n") ||
		!strings.Contains(errOut, "check 2") {
		t.Errorf("gate: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if q := strip(s.last()).(operations.GateRequest); q.Spec != "oci://r.example/echo@sha256:ab" || q.Against != "/work/rel/dist.yaml" {
		t.Errorf("request %+v", q)
	}
}

// digest and fingerprint stand for what the operations fake makes: the digest of an
// image and the fingerprint of the kernel's new certificate.
var (
	digest      = regexp.MustCompile(`@sha256:[0-9a-f]{64}`)
	fingerprint = regexp.MustCompile(`(made for /site: )[A-Za-z0-9+/]{43}=`)
)

func normal(s string) string {
	return fingerprint.ReplaceAllString(digest.ReplaceAllString(s, "@sha256:<d>"), "${1}<fp>")
}

// plugin start <id> calls Start with the home and the id and prints on stderr alone, each
// with exit 0: the paths and the notes of the write phase; one line for the instance,
// started, running or restarted, with the image reference by digest of the running
// container; and one for the kernel container, attached, already attached, or none, which
// names the command that attaches one that starts later and says that a kernel on the
// host does not reach the network of a unit (ADR-061 decision 45, its notes of 2026-11-28
// and 2026-12-07; ADR-047 decision 44). It runs on the operations fake.
func TestStartPrintsTheInstanceAndTheKernel(t *testing.T) {
	rec := world(t, fakeOps(t, opsfake.Config{Remote: map[string]opsfake.Remote{"acme/a": {}, "acme/b": {NoPin: true, NoEndpoint: true}},
		Runtime: opsfake.Runtime{Kernel: "aiops-kernel", Running: []string{"acme/b"}}}))
	for _, c := range []struct{ id, want string }{
		{"acme/a", "started acme/a: registry.fake/acme/a@sha256:<d>\nkernel container aiops-kernel: attached\n"},
		{"acme/a", "running acme/a: registry.fake/acme/a@sha256:<d>\nkernel container aiops-kernel: already attached\n"},
		{"acme/b", "wrote /site/remote/instances/acme/b\nwrote /site/remote/pins/acme/b/cert.pem\nwrote /site/remote/sidecars.json\n" +
			"a new credential was made for acme/b\nthe endpoint of acme/b was written again\n" +
			"restarted acme/b: registry.fake/acme/b@sha256:<d>\nkernel container aiops-kernel: attached\n"},
	} {
		if code, out, errOut := dispatch(t, rec, "plugin", "start", c.id); code != 0 || out != "" || normal(errOut) != c.want {
			t.Errorf("plugin start %s: exit %d, stdout %q, stderr %q; want stderr %q", c.id, code, out, errOut, c.want)
		}
	}
	none := world(t, fakeOps(t, opsfake.Config{Remote: map[string]opsfake.Remote{"acme/a": {}}}))
	want := "started acme/a: registry.fake/acme/a@sha256:<d>\nno kernel container of /site runs on this container runtime: " +
		"run \"aiopsctl plugin start acme/a\" again once it runs; a kernel that runs on the host does not reach the network of a unit\n"
	if code, out, errOut := dispatch(t, none, "plugin", "start", "acme/a"); code != 0 || out != "" || normal(errOut) != want {
		t.Errorf("plugin start with no kernel container: exit %d, stdout %q, stderr %q; want stderr %q", code, out, errOut, want)
	}
}

// The line of the 5 s wait, which the library writes through the progress writer after
// an attach that leaves the no-network mode, on Docker alone, follows the line of the
// instance and precedes that of the kernel container; with none, as on Podman, no line
// of a wait is printed. The lines of the write phase, the label of the directory of the
// instance among its notes, come first. On Podman with no kernel container, the step that
// makes the network of the kernel container, which the library writes through the same
// writer, precedes the line of none (ADR-061 decision 45, its notes of 2026-11-28,
// 2026-12-07 and 2026-12-08; ADR-047 decision 69, its note of 2026-12-07).
func TestStartHoldsTheWaitAfterTheInstance(t *testing.T) {
	wait := "waiting 5 s after the first attach of the kernel container aiops-kernel: its resolver reads the new network within that time\n"
	s := &stub{st: operations.Started{ID: "acme/a", Outcome: "started", Image: "registry.example/acme/a@sha256:ab", Target: "compose",
		Kernel: "attached", KernelContainer: "aiops-kernel", Change: operations.Change{
			Written: []string{"/site/remote/instances/acme/a", "/site/remote/pins/acme/a/cert.pem"},
			Notes:   []string{"a new credential was made for acme/a", "/site/remote/instances/acme/a: labelled container_file_t"}}}, prog: wait}
	rec := world(t, s)
	code, out, errOut := dispatch(t, rec, "plugin", "start", "acme/a")
	if want := "wrote /site/remote/instances/acme/a\nwrote /site/remote/pins/acme/a/cert.pem\na new credential was made for acme/a\n" +
		"/site/remote/instances/acme/a: labelled container_file_t\nstarted acme/a: registry.example/acme/a@sha256:ab\n" + wait +
		"kernel container aiops-kernel: attached\n"; code != 0 || out != "" || errOut != want {
		t.Errorf("plugin start on Docker: exit %d, stdout %q, stderr %q; want stderr %q", code, out, errOut, want)
	}
	if q, _ := s.last().(operations.StartRequest); q.Home != "/site" || q.ID != "acme/a" || q.Env == nil || q.Progress == nil {
		t.Errorf("request %+v", q)
	}
	s.prog = ""
	if code, _, errOut := dispatch(t, rec, "plugin", "start", "acme/a"); code != 0 || strings.Contains(errOut, "waiting") || !strings.Contains(errOut, "attached") {
		t.Errorf("plugin start on Podman: exit %d, stderr %q", code, errOut)
	}
	step := "the kernel container of /site joins the network aiops-kernel-61f461fe44f7e2fe on Podman: " +
		"make it with \"podman network create --internal aiops-kernel-61f461fe44f7e2fe\"\n"
	s.st, s.prog = operations.Started{ID: "acme/a", Outcome: "started", Image: "registry.example/acme/a@sha256:ab", Target: "systemd", Kernel: "none"}, step
	code, out, errOut = dispatch(t, rec, "plugin", "start", "acme/a")
	if want := "started acme/a: registry.example/acme/a@sha256:ab\n" + step + "no kernel container of /site runs on this container runtime: " +
		"run \"aiopsctl plugin start acme/a\" again once it runs; a kernel that runs on the host does not reach the network of a unit\n"; code != 0 || out != "" || errOut != want {
		t.Errorf("plugin start on Podman with no kernel container: exit %d, stdout %q, stderr %q; want stderr %q", code, out, errOut, want)
	}
}

// Each refusal of plugin start exits 1 with the library's text whole, after the paths
// and the notes that the write phase kept, and prints neither the instance nor the
// kernel container. The texts are the ones that the library words, the refusals of the
// unit among them (ADR-061 decision 45, its notes of 2026-11-28 and 2026-12-07; G3-D13).
// With no home it is a usage error, exit 2.
func TestStartRefusals(t *testing.T) {
	refused := func(text string) error { return fmt.Errorf("%w: %s", operations.ErrRefused, text) }
	const of = " exists and is not the network of the unit of acme/a of /site: "
	kept := operations.Change{Written: []string{"/site/remote/pins/acme/a/cert.pem"}, Notes: []string{"/site/remote/instances/acme/a: labelled container_file_t"}}
	s := &stub{st: operations.Started{Change: kept}}
	rec := world(t, s)
	for _, err := range []error{
		fmt.Errorf("%w: docker: Cannot connect to the Docker daemon", launch.ErrNoRuntime),
		fmt.Errorf("%w: podman: rootful Podman runs no unit of remote code", launch.ErrNoRuntime),
		refused("/site holds no unit of acme/a: no remote artifact of that id is installed"),
		refused("the unit of acme/a in /site is not what install renders for the locked artifact: compose.yaml differs at byte 212: " +
			"remove the plugin from each profile that names it and install it again"),
		refused("refused: acme/a is denied with check 5: the record names no signer of trust.yaml: nothing was started"),
		refused("a container named remote-plugin-acme-a runs and is not the unit of acme/a of /site: another image digest"),
		refused("a network named remote-plugin-acme-a" + of + "it is not internal: nothing was started"),
		refused("a network named remote-plugin-acme-a" + of + "the host holds the address 192.0.2.1 in it: the instance that this run started was stopped"),
		refused("a network named remote-plugin-acme-a" + of + "web is a member and is neither the instance nor the kernel container of /site: nothing was started"),
		refused("the instance of acme/a runs as the uid 0 on the host, which is root: the instance that this run started was stopped"),
		refused("two running containers bind /site/run: aiops-a, aiops-b: nothing was started"),
		refused("the container runtime does not report the user of remote-plugin-acme-a: the instance that this run started was stopped"),
	} {
		s.err = err
		code, out, errOut := dispatch(t, rec, "plugin", "start", "acme/a")
		want := "wrote /site/remote/pins/acme/a/cert.pem\n/site/remote/instances/acme/a: labelled container_file_t\naiopsctl: plugin start: " + err.Error() + "\n"
		if code != 1 || out != "" || errOut != want {
			t.Errorf("%v: exit %d, stdout %q, stderr %q; want exit 1 and stderr %q", err, code, out, errOut, want)
		}
	}
	// A refusal after the attach, which stopped the instance, prints none of the lines of
	// the run held for after the line of the instance, the wait of the undone attach among them.
	s.prog = "waiting 5 s after the first attach of the kernel container aiops-kernel: its resolver reads the new network within that time\n"
	s.err = refused("the running container of acme/a has the image sha256:dd, and the locked artifact pins sha256:ab: the instance that this run started was stopped")
	want := "wrote /site/remote/pins/acme/a/cert.pem\n/site/remote/instances/acme/a: labelled container_file_t\naiopsctl: plugin start: " + s.err.Error() + "\n"
	if code, out, errOut := dispatch(t, rec, "plugin", "start", "acme/a"); code != 1 || out != "" || errOut != want {
		t.Errorf("a refusal after the attach: exit %d, stdout %q, stderr %q; want exit 1 and stderr %q", code, out, errOut, want)
	}
	s.prog = ""
	s.err = fmt.Errorf("%w: no home: %s is unset or empty", operations.ErrUsage, operations.HomeVar)
	if code, _, errOut := dispatch(t, rec, "plugin", "start", "acme/a"); code != 2 || !strings.Contains(errOut, "usage: aiopsctl plugin start <id>") {
		t.Errorf("plugin start with no home: exit %d, stderr %q; want a usage error", code, errOut)
	}
}

// plugin renew-kernel calls RenewKernel with the home and prints on stderr alone the
// paths and the note of its write phase, then one line per installed remote plugin id:
// restarted with its image, not running, or not restarted with its reason and the
// command to run, aiopsctl plugin start where the container was stopped, or the restart
// of its target, docker restart or systemctl restart, where it was not, with the clause
// that the instance still trusts the old certificate until then. It exits 0 where every unit that ran was restarted; where one was not, the new pair is
// kept and it exits 1 with a line that names the home and those units. A refusal exits 1
// and a missing home 2 (ADR-061 decisions 70, 72 and 73).
func TestRenewKernelPrintsEveryUnit(t *testing.T) {
	cfg := opsfake.Config{Remote: map[string]opsfake.Remote{"acme/a": {}, "acme/b": {}}, Runtime: opsfake.Runtime{Kernel: "aiops-kernel", Running: []string{"acme/a"}}}
	code, out, errOut := dispatch(t, world(t, fakeOps(t, cfg)), "plugin", "renew-kernel")
	want := "wrote /site/remote/kernel\nwrote /site/remote/instances\na new kernel pair was made for /site: <fp>\n" +
		"restarted acme/a: registry.fake/acme/a@sha256:<d>\nnot running acme/b: the instance reads the new certificate at its next start\n"
	if code != 0 || out != "" || normal(errOut) != want {
		t.Errorf("plugin renew-kernel: exit %d, stdout %q, stderr %q; want stderr %q", code, out, errOut, want)
	}
	cfg.Runtime.RestartFails = true
	code, out, errOut = dispatch(t, world(t, fakeOps(t, cfg)), "plugin", "renew-kernel")
	want = "a new kernel pair was made for /site: <fp>\nnot restarted acme/a: the start of acme/a fails: run \"aiopsctl plugin start acme/a\"\n" +
		"not running acme/b: the instance reads the new certificate at its next start\n" +
		"aiopsctl: plugin renew-kernel: the new kernel pair of /site is kept, and these units were not restarted: acme/a\n"
	if code != 1 || out != "" || !strings.HasSuffix(normal(errOut), want) {
		t.Errorf("a restart that fails: exit %d, stdout %q, stderr %q; want exit 1 and stderr ending %q", code, out, errOut, want)
	}
	// The command of a container that was not stopped is the restart of its target.
	s := &stub{rk: operations.Renewed{Units: []operations.UnitDone{{ID: "acme/a", Outcome: operations.UnitNotRestarted,
		Reason: "the stop of remote-plugin-acme-a failed", Command: "docker restart remote-plugin-acme-a", Target: "compose"},
		{ID: "acme/b", Outcome: operations.UnitNotRestarted, Reason: "the service manager refused the stop of remote-plugin-acme-b.service",
			Command: "systemctl restart remote-plugin-acme-b", Target: "systemd"}}},
		err: fmt.Errorf("%w: acme/a, acme/b", operations.ErrNotRestarted)}
	code, _, errOut = dispatch(t, world(t, s), "plugin", "renew-kernel")
	want = "not restarted acme/a: the stop of remote-plugin-acme-a failed: the instance trusts the old certificate until it restarts: run \"docker restart remote-plugin-acme-a\"\n" +
		"not restarted acme/b: the service manager refused the stop of remote-plugin-acme-b.service: the instance trusts the old certificate until it restarts: " +
		"run \"systemctl restart remote-plugin-acme-b\"\n" +
		"aiopsctl: plugin renew-kernel: the new kernel pair of /site is kept, and these units were not restarted: acme/a, acme/b\n"
	if q, _ := s.last().(operations.RenewKernelRequest); code != 1 || errOut != want || q.Home != "/site" || q.Env == nil {
		t.Errorf("containers that were not stopped: exit %d, stderr %q, request %+v; want exit 1 and stderr %q", code, errOut, q, want)
	}
	for _, c := range []struct {
		cfg  opsfake.Config
		want string
	}{
		{opsfake.Config{}, "aiopsctl: plugin renew-kernel: operations: refused: /site holds no kernel pair: no remote artifact is installed\n"},
		{opsfake.Config{Remote: cfg.Remote, Runtime: opsfake.Runtime{None: true}}, "aiopsctl: plugin renew-kernel: no container runtime: the fake holds none\n"},
	} {
		if code, out, errOut := dispatch(t, world(t, fakeOps(t, c.cfg)), "plugin", "renew-kernel"); code != 1 || out != "" || errOut != c.want {
			t.Errorf("a refusal: exit %d, stdout %q, stderr %q; want exit 1 and stderr %q", code, out, errOut, c.want)
		}
	}
	s.err = fmt.Errorf("%w: no home: %s is unset or empty", operations.ErrUsage, operations.HomeVar)
	if code, _, errOut := dispatch(t, world(t, s), "plugin", "renew-kernel"); code != 2 || !strings.Contains(errOut, "usage: aiopsctl plugin renew-kernel") {
		t.Errorf("plugin renew-kernel with no home: exit %d, stderr %q; want a usage error", code, errOut)
	}
}

// plugin check of remote code on a host with no container runtime: step 7 is not run,
// with what the host lacks under it; the check prints no attestation and exits 0, since
// no step failed. A warning of step 1, as the one of a network entry of a remote
// manifest, is printed as every warning (ADR-061 decisions 53 and 62; G3-D31).
func TestCheckReportsAStepThatDidNotRun(t *testing.T) {
	s := &stub{rep: operations.CheckReport{Steps: []operations.Step{
		{N: 1, Name: "manifest", Outcome: operations.StepPass, Diagnostics: []launch.Diagnostic{{Check: "1", File: "plugin.yaml", Warning: true,
			Text: "network names api.example.com:443, which plugin install refuses until its allow list is built"}}},
		{N: 7, Name: "pack and verify", Outcome: operations.StepNotRun, Diagnostics: []launch.Diagnostic{{Check: "7",
			Text: "no container runtime: docker: exec: \"docker\": executable file not found: the gate read the manifest; pack, sign and verify did not run"}}},
		{N: 8, Name: "scenario", Outcome: operations.StepNotApplicable}}, NotRun: []int{7}}}
	code, out, errOut := dispatch(t, world(t, s), "plugin", "check")
	for _, w := range []string{"step 1 manifest: pass\n  warning: plugin.yaml: network names api.example.com:443", "step 7 pack and verify: not run\n  no container runtime: docker: ",
		"pack, sign and verify did not run\nstep 8 scenario: not applicable\nno attestation: step 7 did not run\n"} {
		if !strings.Contains(errOut, w) {
			t.Errorf("stderr lacks %q:\n%s", w, errOut)
		}
	}
	if code != 0 || out != "" || strings.Contains(errOut, "the attestation it would sign") {
		t.Errorf("plugin check with step 7 not run: exit %d, stdout %q, stderr %q; want exit 0 and no attestation", code, out, errOut)
	}
}

// plugin inspect of remote code prints its image reference by digest, after the
// runtimes, quoted as every value of the artifact (ADR-061 decision 56).
func TestInspectPrintsTheImage(t *testing.T) {
	s := &stub{in: operations.Inspected{Digest: "sha256:ab", ID: "acme/x", Version: "0.1.0", Runtimes: []string{"remote"},
		Image: "registry.example/acme/x@sha256:cd"}}
	code, out, errOut := dispatch(t, world(t, s), "plugin", "inspect", "oci://registry.example/acme/x@sha256:ab")
	if want := "digest: sha256:ab\nid: acme/x\nversion: 0.1.0\nruntimes: [remote]\nimage: registry.example/acme/x@sha256:cd\nsigner: not verified\n"; code != 0 || errOut != "" || out != want {
		t.Errorf("plugin inspect of remote code: exit %d, stdout %q, stderr %q; want stdout %q", code, out, errOut, want)
	}
}

// plugin new passes --runtime to New as given, and "" without it, so that the library
// takes the default of the language (ADR-061 decision 50).
func TestNewPassesTheRuntime(t *testing.T) {
	s := &stub{}
	rec := world(t, s)
	if code, _, errOut := dispatch(t, rec, "plugin", "new", "echoers", "acme/echo", "--lang", "go", "--runtime", "remote", "--contrib"); code != 0 || len(s.news) != 1 {
		t.Fatalf("plugin new --runtime remote: exit %d, stderr %q", code, errOut)
	}
	dispatch(t, rec, "plugin", "new", "stampers", "acme/stamp")
	if r := s.news[0]; r.Runtime != "remote" || r.Lang != "go" || !r.Contrib || r.Dir != "/work/echo" || len(s.news) != 2 || s.news[1].Runtime != "" {
		t.Errorf("requests %+v", s.news)
	}
}

// plugin smoke passes --repository to Smoke, which requires it for remote code as it
// requires --modcache for in-process code, and reads neither for the other code, so the
// command line requires neither; a usage error of the library exits 2 with the synopsis
// (ADR-061 decisions 55, 71 and 74).
func TestSmokePassesTheRepository(t *testing.T) {
	const release = "oci://registry.example/aiops/release@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	s := &stub{}
	rec := world(t, s)
	code, out, errOut := dispatch(t, rec, "plugin", "smoke", "echo", "--against", release, "--repository", "registry.example/acme/echo")
	if q, _ := s.last().(operations.BuildRequest); code != 0 || out != "" || q.Repository != "registry.example/acme/echo" || q.ModCache != "" || q.Plugin != "/work/echo" {
		t.Errorf("plugin smoke --repository: exit %d, stdout %q, stderr %q, request %+v", code, out, errOut, q)
	}
	s.err = fmt.Errorf("%w: plugin smoke of remote code takes --repository <repository>: remote code runs from a registry only", operations.ErrUsage)
	if code, _, errOut := dispatch(t, rec, "plugin", "smoke", "echo", "--against", release); code != 2 || !strings.Contains(errOut, "remote code runs from a registry only") ||
		!strings.Contains(errOut, "usage: aiopsctl plugin smoke <dir> --against <release> [--repository <repository>] [--modcache <dir>]") {
		t.Errorf("plugin smoke of remote code with no repository: exit %d, stderr %q; want a usage error with the synopsis", code, errOut)
	}
}

// What the library words for remote code reaches the operator whole, with the exit that
// ADR-061 gives it: plugin verify with the step image and the outcome not-run, the
// reasons of decisions 84 and 85 among them, exits 1 and names those steps; refusals 1
// and 2 of plugin enable exit 1, and its not-running line exits 0; a disable or a remove
// whose stop failed exits 1 after the lines of the submission, and the line of the
// systemd target is printed among the notes; and a failed generation whose row holds
// what a peer could send is printed quoted (ADR-061 decisions 49, 52, 54, 61, 66, 84 and
// 85; ADR-047 decision 37). These pass on the commands as they stand.
func TestPrintsTheWordsOfTheLibraryForRemoteCode(t *testing.T) {
	s := &stub{}
	rec := world(t, s)
	for _, reason := range []string{"no kernel image: /site/image.yaml: open /site/image.yaml: no such file or directory",
		"no suite run: exit 125: the runner container did not start"} {
		s.v = operations.Verified{Digest: "sha256:ab", Signer: "k", Steps: []operations.VerifyStep{{Name: "signature", Outcome: "pass"}, {Name: "attestation", Outcome: "pass"},
			{Name: "image", Outcome: "pass"}, {Name: "suites", Outcome: "not-run", Reason: reason}}}
		code, out, errOut := dispatch(t, rec, "plugin", "verify", "oci://registry.example/acme/x@sha256:ab")
		if code != 1 || !strings.Contains(out, "step image: pass: \nstep suites: not-run: "+reason+"\n") || !strings.Contains(errOut, "suites not-run") {
			t.Errorf("verify with suites not run: exit %d, stdout %q, stderr %q", code, out, errOut)
		}
	}
	s.v.Steps[2] = operations.VerifyStep{Name: "image", Outcome: "not-run", Reason: "no container runtime: docker: exec: \"docker\": executable file not found"}
	if code, out, errOut := dispatch(t, rec, "plugin", "verify", "artifact"); code != 1 || !strings.Contains(out, "step image: not-run: no container runtime: docker: ") ||
		!strings.Contains(errOut, "image not-run, suites not-run") {
		t.Errorf("verify with no runtime: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	for _, text := range []string{
		"the endpoint table of /site holds no endpoint of acme/a, the plugin of the row a:echo: run \"aiopsctl plugin start acme/a\"",
		"/site holds no pin of acme/a, the plugin of the row a:echo: its credential was revoked: run \"aiopsctl plugin start acme/a\"",
	} {
		s.err = fmt.Errorf("%w: %s", operations.ErrRefused, text)
		if code, out, errOut := dispatch(t, rec, "plugin", "enable", "a:echo"); code != 1 || out != "" || errOut != "aiopsctl: plugin enable: operations: refused: "+text+"\n" {
			t.Errorf("enable refused: exit %d, stdout %q, stderr %q", code, out, errOut)
		}
	}
	note := "the instance of acme/a is not checked until a process runs dev: start it with \"aiopsctl plugin start acme/a\""
	s.ch, s.err = operations.Change{Outcome: operations.NotRunning, Notes: []string{note}}, nil
	if code, out, errOut := dispatch(t, rec, "plugin", "enable", "a:echo", "--profile", "dev"); code != 0 || out != "" || errOut != note+"\nnot-running\n" {
		t.Errorf("enable with no process: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	root := "the copy of remote-plugin-acme-a.service that root installed stays enabled in the service manager"
	for _, c := range []struct{ argv, text string }{
		{"disable a:echo", "the row a:echo is disabled and the credential of acme/a is revoked; its unit was not stopped: Unit remote-plugin-acme-a.service not loaded: " +
			"run \"systemctl stop remote-plugin-acme-a\""},
		{"remove acme/a --profile dev", "acme/a is removed from dev and its credential is revoked; its unit was not stopped: no container runtime: docker: " +
			"run \"docker stop remote-plugin-acme-a\""},
	} {
		s.ch = operations.Change{Notes: []string{root}, Result: &wire.Result{Status: reload.Passed, Generation: 4, Digest: "ab"},
			Unit: operations.UnitDone{ID: "acme/a", Outcome: operations.UnitNotStopped, Target: "systemd"}}
		s.err = notStopped(c.text)
		want := root + "\nresult passed, generation 4, digest ab\naiopsctl: plugin " + strings.Fields(c.argv)[0] + ": operations: " + c.text + "\n"
		if code, out, errOut := dispatch(t, rec, append([]string{"plugin"}, strings.Fields(c.argv)...)...); code != 1 || out != "" || errOut != want {
			t.Errorf("plugin %s with a stop that failed: exit %d, stdout %q, stderr %q; want %q", c.argv, code, out, errOut, want)
		}
	}
	// A submission kept with no confirmed result and a stop that failed: the line of the
	// outcome, then both errors, each a line of its own, and exit 1 (ADR-061 decision 49).
	s.ch = operations.Change{Outcome: operations.RestartRequired, Reason: operations.ReasonNoAnswer,
		Unit: operations.UnitDone{ID: "acme/a", Outcome: operations.UnitNotStopped, Target: "compose"}}
	stop := "the row a:echo is disabled and the credential of acme/a is revoked; its unit was not stopped: the stop fails: run \"docker stop remote-plugin-acme-a\""
	s.err = errors.Join(fmt.Errorf("%w: restart-required: the process that runs dev took no request", operations.ErrSubmission), notStopped(stop))
	if code, out, errOut := dispatch(t, rec, "plugin", "disable", "a:echo"); code != 1 || out != "" || !strings.HasPrefix(errOut, "restart-required: no-answer\naiopsctl: plugin disable: ") ||
		!strings.HasSuffix(errOut, "took no request\noperations: "+stop+"\n") {
		t.Errorf("disable with no answer and a stop that failed: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	s.ch = operations.Change{Result: &wire.Result{Status: reload.RolledBack, Generation: 5}}
	s.err = fmt.Errorf("%w: rolled back at generation 5: row a:echo fail: the instance of acme/a did not answer: run \"aiopsctl plugin start acme/a\"; \x1b[2K\rrow b fail: \u009b2K",
		operations.ErrSubmission)
	if code, _, errOut := dispatch(t, rec, "plugin", "enable", "a:echo"); code != 1 || strings.ContainsAny(errOut, "\x1b\r\u009b") || !strings.Contains(errOut, `run \"aiopsctl plugin start acme/a\"`) {
		t.Errorf("a failed generation: exit %d, stderr %q; want it quoted, with no control character", code, errOut)
	}
}

// ADR-063 decision 27, C2: show the row's state without changing the
// server's reason or guessing why a different row failed.
func TestEnablePrintsTheFailedRowStateApartFromTheReason(t *testing.T) {
	const reason = `the instance of acme/a did not answer: run "aiopsctl plugin start acme/a"`
	s := &stub{}
	rec := world(t, s)
	s.ch = operations.Change{Result: &wire.Result{Status: reload.RolledBack, Generation: 5,
		Report: wire.Report{Rows: []wire.Row{
			{ID: "b", Outcome: "pass", State: "ACTIVE"},
			{ID: "a:echo", Outcome: "fail", State: "PENDING", Detail: reason},
		}}}}
	s.err = fmt.Errorf("%w: rolled back at generation 5: row a:echo fail: %s", operations.ErrSubmission, reason)
	code, out, text := dispatch(t, rec, "plugin", "enable", "a:echo")
	if code != 1 || out != "" || !strings.Contains(text, "row a:echo fail: "+reason) || strings.Count(text, reason) != 1 {
		t.Fatalf("enable: exit %d, stdout %q, stderr %q", code, out, text)
	}
	if !strings.Contains(text, "row a:echo: not ACTIVE (PENDING)\n") || strings.Count(text, "not ACTIVE") != 1 {
		t.Errorf("missing the state of the failed row alone: %q", text)
	}
}

// notStopped is the error of the library for a stop that failed, in the words of ADR-061
// decision 49: the head of the library and the text, matching ErrNotStopped.
type notStopped string

func (e notStopped) Error() string   { return "operations: " + string(e) }
func (notStopped) Is(err error) bool { return err == operations.ErrNotStopped }

// A restart wait belongs to the run phase, after the files and the note
// of the write phase, even if a later unit fails (ADR-061 decision 70).
func TestRenewKernelHoldsProgressUntilAfterTheWritePhase(t *testing.T) {
	const wait = "waiting 5 s after the first attach of the kernel container aiops-kernel: its resolver reads the new network within that time\n"
	s := &stub{prog: wait, rk: operations.Renewed{
		Change: operations.Change{Written: []string{"/site/remote/instances/acme/a", "/site/remote/kernel"}, Notes: []string{"a new kernel pair was made for /site: <fp>"}},
		Units:  []operations.UnitDone{{ID: "acme/a", Outcome: operations.UnitRestarted, Image: "registry.example/acme/a@sha256:ab"}},
	}}
	const first = "wrote /site/remote/instances/acme/a\nwrote /site/remote/kernel\na new kernel pair was made for /site: <fp>\n" + wait + "restarted acme/a: registry.example/acme/a@sha256:ab\n"
	for _, code := range []int{0, 1} {
		want := first
		if code == 1 {
			s.err = operations.ErrNotRestarted
			s.rk.Units = append(s.rk.Units, operations.UnitDone{ID: "acme/b", Outcome: operations.UnitNotRestarted, Reason: "start failed", Command: "aiopsctl plugin start acme/b"})
			want += "not restarted acme/b: start failed: run \"aiopsctl plugin start acme/b\"\naiopsctl: plugin renew-kernel: the new kernel pair of /site is kept, and these units were not restarted: acme/b\n"
		}
		if got, out, stderr := dispatch(t, world(t, s), "plugin", "renew-kernel"); got != code || out != "" || stderr != want {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit %d and stderr %q", got, out, stderr, code, want)
		}
	}
}

// The test stores of plugin smoke and plugin verify reach the library as they are written
// (ADR-064 decision 37).
func TestSmokeAndVerifyTakeTheTestStores(t *testing.T) {
	const dsn, s3 = "postgres://db/x", "http://id:secret@s3/bucket"
	s := &stub{v: operations.Verified{Passed: true}}
	rec := world(t, s)
	flags := []string{"--against", "oci://r.example/release@sha256:ab", "--modcache", "mod", "--dsn", dsn, "--s3", s3, "--network", "stores"}
	for _, name := range []string{"smoke", "verify"} {
		if code, _, errOut := dispatch(t, rec, append([]string{"plugin", name, "x"}, flags...)...); code != 0 {
			t.Fatalf("plugin %s: exit %d, stderr %q", name, code, errOut)
		}
		switch q := s.last().(type) {
		case operations.BuildRequest:
			if name != "smoke" || q.DSN != dsn || q.S3 != s3 || q.Network != "stores" {
				t.Errorf("plugin %s: request %+v", name, q)
			}
		case operations.SpecRequest:
			if name != "verify" || q.DSN != dsn || q.S3 != s3 || q.Network != "stores" {
				t.Errorf("plugin %s: request %+v", name, q)
			}
		default:
			t.Errorf("plugin %s: request %T", name, q)
		}
	}
}

// plugin pack, plugin verify and plugin smoke take the seed of plugin check, by its absolute
// path: each runs the suites again (ADR-041, the addition of 2026-12-23 under decision 35).
func TestPackVerifyAndSmokeNameTheSeed(t *testing.T) {
	s := &stub{v: operations.Verified{Passed: true}}
	rec := world(t, s)
	for _, argv := range [][]string{{"pack", "x"}, {"verify", "x"}, {"smoke", "x", "--against", "oci://r.example/release@sha256:ab"}} {
		if code, _, errOut := dispatch(t, rec, append([]string{"plugin"}, append(argv, "--seed", "seed.json")...)...); code != 0 {
			t.Errorf("plugin %s: exit %d, stderr %q", argv[0], code, errOut)
			continue
		}
		if got := fmt.Sprintf("%+v", s.last()); !strings.Contains(got, "Seed:/work/seed.json") {
			t.Errorf("plugin %s: request %s", argv[0], got)
		}
	}
}
