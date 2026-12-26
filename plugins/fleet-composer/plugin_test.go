// SPDX-License-Identifier: Apache-2.0

package fleetcomposer_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/grafana/alloy/syntax/ast"
	"github.com/grafana/alloy/syntax/parser"
	"github.com/grafana/alloy/syntax/token"

	fleetcomposer "github.com/mutex-solutions/aiops-platform/plugins/fleet-composer"
	"github.com/mutex-solutions/aiops-platform/plugins/fleet-composer/internal/composer"
	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0/conformance"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// limits are short enough for the cases that wait for each. No case depends on a value.
var limits = map[string]any{"deadline": "200ms", "rest": "50ms"}

// The dispatcher passes the guard half, with the parser of the agent.
func TestConformance(t *testing.T) { conformance.Run(t, MountFleettemplates) }

// MountFleettemplates is the mount that step 5 of plugin check looks up by its name.
func MountFleettemplates(t *testing.T) (conformance.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	return conformance.Dispatcher(root.Plugin(fleetcomposer.Plugin, limits), composer.Parse), root
}

// The config is the four limits of the guard, each positive.
func TestConfigIsChecked(t *testing.T) {
	if _, err := fleetcomposer.Plugin.Decode(map[string]any{"deadline": "1s", "inFlight": int64(2), "breakAfter": int64(1), "rest": "30s"}); err != nil {
		t.Errorf("a good config: %v", err)
	}
	for _, raw := range []map[string]any{{"color": "red"}, {"deadline": "0s"}, {"inFlight": int64(0)}, {"breakAfter": int64(-1)}, {"rest": "-1s"}} {
		if _, err := fleetcomposer.Plugin.Decode(raw); err == nil {
			t.Errorf("Decode(%v) passed", raw)
		}
	}
}

// body is a template of the tests.
type body func(v fleettemplates.Values) (string, error)

func (b body) Body(_ context.Context, v fleettemplates.Values) (string, error) { return b(v) }

func logs(v fleettemplates.Values) (string, error) {
	return "local.file_match \"files\" {\n\tpath_targets = " + v.Fields["files"] + "\n\tenabled      = " + v.Fields["journal"] +
		"\n}\n\nloki.source.file \"files\" {\n\ttargets    = local.file_match.files.targets\n\tforward_to = [argument.logs.value]\n}\n", nil
}

var (
	self     = fleettemplates.Spec{Name: fleettemplates.SelfMonitoring, Floor: "C", Digest: "1", Receivers: []fleettemplates.Signal{"metrics", "logs", "profiles"}}
	hostLogs = fleettemplates.Spec{Name: "host-logs", Feature: "hostLogs", Floor: "C", Default: true, Digest: "1", Receivers: []fleettemplates.Signal{"logs"},
		Fields: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"files":{"type":"array","items":{"type":"string"},"default":[]},"journal":{"type":"boolean","default":true}}}`)}
	traces = fleettemplates.Spec{Name: "ebpf-traces", Feature: "ebpfTraces", Floor: "B", Default: true, Digest: "1", Receivers: []fleettemplates.Signal{"metrics", "otlp"}}
)

// rendered is a template that names the system of the host.
func rendered(name string) body {
	return func(v fleettemplates.Values) (string, error) {
		return fmt.Sprintf("probe %q {\n\ton = [%q, %q, %q]\n}", name, v.OS, v.Arch, v.Tier), nil
	}
}

type contribution struct {
	spec fleettemplates.Spec
	body body
}

var set = []contribution{{self, rendered("self")}, {hostLogs, logs}, {traces, rendered("traces")}}

// mount mounts the composer with a row per contribution, in their order, and returns its registry.
func mount(t testing.TB, config map[string]any, rows ...contribution) fleettemplates.Registry {
	t.Helper()
	root := kerneltest.New(t)
	if err := root.Plugin(fleetcomposer.Plugin, config).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	var reg fleettemplates.Registry
	need := []kernel.Dep{kernel.Need(fleettemplates.Key)}
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/consumer", Inject: need,
		Apply: func(c *kernel.Context, _ any) error { reg = fleettemplates.Key.Of(c); return nil }}))
	for _, r := range rows {
		kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/" + r.spec.Name, Inject: need,
			Apply: func(c *kernel.Context, _ any) error { return fleettemplates.Key.Of(c).Register(c, r.spec, r.body) }}))
	}
	return reg
}

// input is a host of tier A with the blocks of one document.
func input(t testing.TB, reg fleettemplates.Registry, features map[string]any) fleettemplates.Input {
	t.Helper()
	b, err := json.Marshal(map[string]any{"apiVersion": "aiops/v1", "kind": "AgentFeatures", "metadata": map[string]any{"name": "prod-linux"}, "features": features})
	if err != nil {
		t.Fatal(err)
	}
	d, err := reg.Validate(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	return fleettemplates.Input{Pipelines: []fleettemplates.Selected{{Revision: "1", Document: d}}, Tier: "A", OS: "linux", Arch: "amd64",
		AgentMinor: "1.21", Composer: reg.Version(t.Context())}
}

// strs returns the value of every string literal of f, and the names of its blocks.
func strs(t testing.TB, content string) (values, blocks []string) {
	t.Helper()
	f, err := parser.ParseFile("composed", []byte(content))
	if err != nil {
		t.Fatalf("%v\n%s", err, content)
	}
	ast.Walk(visitor(func(n ast.Node) {
		switch x := n.(type) {
		case *ast.LiteralExpr:
			if x.Kind == token.STRING {
				s, err := strconv.Unquote(x.Value)
				if err != nil {
					t.Fatal(err)
				}
				values = append(values, s)
			}
		case *ast.BlockStmt:
			blocks = append(blocks, x.GetBlockName()+" "+x.Label)
		}
	}), f)
	return values, blocks
}

type visitor func(ast.Node)

func (v visitor) Visit(n ast.Node) ast.Visitor {
	if n != nil {
		v(n)
	}
	return v
}

// A hostile glob cannot close its string: the tree that the parser of the agent reads holds it as
// one literal, and has the blocks that a harmless glob gives.
func TestAHostileGlobStaysALiteral(t *testing.T) {
	reg := mount(t, nil, set...)
	compose := func(glob string) ([]string, []string) {
		out, err := reg.Compose(t.Context(), input(t, reg, map[string]any{"hostLogs": map[string]any{"files": []any{glob}}}))
		if err != nil {
			t.Fatalf("%q: %v", glob, err)
		}
		return strs(t, out.Content)
	}
	benign, blocks := compose("/var/log/app/*.log")
	if !slices.Contains(benign, "/var/log/app/*.log") {
		t.Fatalf("the glob is no literal: %q", benign)
	}
	for _, glob := range []string{
		`/var/log/*.log"]` + "\n}\n}\nlocal.file \"stolen\" {\n\tfilename = \"/etc/shadow\"\n}\n//",
		`"`, `\`, `\"`, `${sys.env("AIOPS_AGENT_ID")}`, "a\r\nb", "`", "/*", "*/", "//", "\x00\x1b[2J", "\u2028\ufeff\U0010ffff", `\x22\u0022\042`, "",
	} {
		values, got := compose(glob)
		if !slices.Contains(values, glob) || len(values) != len(benign) || !slices.Equal(got, blocks) {
			t.Errorf("the glob %q gives the blocks %v and the strings %q; want the blocks %v and the glob as it was sent", glob, got, values, blocks)
		}
	}
}

// Compose gives one input the same bytes whatever the order in which the rows came up, from any
// number of callers, and the hash is that of the bytes.
func TestComposeIsDeterministic(t *testing.T) {
	var want fleettemplates.Output
	var key string
	for i := range 8 {
		rows := slices.Clone(set)
		rand.Shuffle(len(rows), func(a, b int) { rows[a], rows[b] = rows[b], rows[a] })
		reg := mount(t, map[string]any{"inFlight": int64(2)}, rows...)
		in := input(t, reg, map[string]any{"hostLogs": map[string]any{"files": []any{"/b", "/a"}, "journal": false}, "ebpfTraces": map[string]any{"enabled": true}})
		if i == 0 {
			var err error
			if want, err = reg.Compose(t.Context(), in); err != nil {
				t.Fatal(err)
			}
			key = in.Key()
		}
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() {
				if got, err := reg.Compose(t.Context(), in); err != nil || got != want {
					t.Errorf("Compose = %s, %v; want %s", got.Hash, err, want.Hash)
				}
			})
		}
		wg.Wait()
		if in.Key() != key || want != fleettemplates.NewOutput(want.Content) {
			t.Errorf("the key is %s, want %s; the hash is %s", in.Key(), key, want.Hash)
		}
	}
}

// The output of a release is fixed: a change of what Compose writes for an input that did not
// change raises Release, or agents with one key would hold two texts. The file of the old
// release goes with it.
func TestRelease(t *testing.T) {
	reg := mount(t, nil, set...)
	out, err := reg.Compose(t.Context(), input(t, reg, map[string]any{"hostLogs": map[string]any{"files": []any{"/var/log/app/*.log"}}}))
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join("testdata", "release-"+composer.Release+".alloy"))
	if err != nil || string(want) != out.Content {
		t.Errorf("the output of release %s is not its file (%v): raise Release and write testdata/release-<Release>.alloy:\n%s", composer.Release, err, out.Content)
	}
	if v := reg.Version(t.Context()); !strings.HasPrefix(v, composer.Release+" ebpf-traces@") || strings.Count(v, "@") != len(set) {
		t.Errorf("Version = %q; want the release and the digest of each of %d templates", v, len(set))
	}
}

// The writers are the four of 04-c3-agent-fleet-gateway.md section 2.3, whatever is enabled, and
// each template is one declared block with one instance.
func TestTheBlocksOfAComposition(t *testing.T) {
	reg := mount(t, nil, set...)
	in := input(t, reg, map[string]any{"hostLogs": map[string]any{"enabled": false}})
	in.Tier = "C"
	out, err := reg.Compose(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	f, err := parser.ParseFile("composed", []byte(out.Content))
	if err != nil {
		t.Fatal(err)
	}
	var top []string
	for _, s := range f.Body {
		b := s.(*ast.BlockStmt)
		top = append(top, b.GetBlockName()+" "+b.Label)
	}
	if want := []string{"prometheus.remote_write fleet", "loki.write fleet", "otelcol.auth.oauth2 fleet", "otelcol.exporter.otlphttp fleet", "pyroscope.write fleet",
		"declare fleet_self_monitoring", "fleet_self_monitoring default"}; !slices.Equal(top, want) {
		t.Errorf("the blocks are %v, want %v", top, want)
	}
}

// An input that no agent has is refused, and so is a stored block that the template of now does
// not take.
func TestComposeRefuses(t *testing.T) {
	reg := mount(t, nil, set...)
	for i, change := range []func(*fleettemplates.Input){
		func(i *fleettemplates.Input) { i.Tier = "D" }, func(i *fleettemplates.Input) { i.OS = "plan9" },
		func(i *fleettemplates.Input) { i.Arch = "amd64\"" }, func(i *fleettemplates.Input) { i.AgentMinor = "1.21\n" },
		func(i *fleettemplates.Input) {
			i.Pipelines[0].Document.Features["hostLogs"] = fleettemplates.Feature{"x": make(chan int)}
		},
	} {
		in := input(t, reg, map[string]any{"hostLogs": map[string]any{}})
		change(&in)
		if out, err := reg.Compose(t.Context(), in); !errors.Is(err, fleettemplates.ErrInput) || out.Content != "" {
			t.Errorf("change %d: Compose = %q, %v; want ErrInput", i, out.Content, err)
		}
	}
	for _, block := range []fleettemplates.Feature{{"files": "one"}, {"files": []any{int64(1)}}, {"old": true}, {"files": []any{"\xff"}}} {
		in := input(t, reg, nil)
		in.Pipelines[0].Document.Features["hostLogs"] = block
		if out, err := reg.Compose(t.Context(), in); err == nil || out.Content != "" {
			t.Errorf("Compose with the block %v = %q, %v; want an error", block, out.Content, err)
		}
	}
	high := self
	high.Floor = "A"
	reg = mount(t, nil, contribution{high, rendered("self")})
	in := input(t, reg, nil)
	in.Tier = "C"
	if out, err := reg.Compose(t.Context(), in); !errors.Is(err, fleettemplates.ErrSelfMonitoring) || out.Content != "" {
		t.Errorf("Compose below the floor of %s = %q, %v; want ErrSelfMonitoring", high.Name, out.Content, err)
	}
}

// A template whose schema or defaults the validator does not read is refused at the registration.
func TestRegisterRefusesABadSchema(t *testing.T) {
	for _, fields := range []string{
		`{"type":"object","additionalProperties":false,"properties":{"a":{"type":"string","maxLength":3}}}`,
		`{"type":"object","additionalProperties":false,"properties":{"a":{"type":"string","default":3}}}`,
		`{"type":"object","additionalProperties":false,"required":["a"]}`,
	} {
		s := hostLogs
		s.Fields = json.RawMessage(fields)
		var err error
		root := kerneltest.New(t)
		kerneltest.Mount(root, fleetcomposer.Plugin, kernel.Define(kernel.Plugin{ID: "test/bad", Inject: []kernel.Dep{kernel.Need(fleettemplates.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				err = fleettemplates.Key.Of(c).Register(c, s, body(logs))
				return nil
			}}))
		if !errors.Is(err, fleettemplates.ErrTemplate) {
			t.Errorf("Register with the fields %s = %v, want ErrTemplate", fields, err)
		}
	}
}

// The breaker is per row and tenant (07-c4-plugin-sdk.md section 4.1): what fails for one tenant
// is still called for another. A template that panics fails its call.
func TestTheBreakerIsPerTenant(t *testing.T) {
	fail := true
	reg := mount(t, map[string]any{"rest": "1h", "breakAfter": int64(1)}, contribution{self, func(fleettemplates.Values) (string, error) {
		if fail {
			panic("boom")
		}
		return "", nil
	}})
	in, a, b := input(t, reg, nil), tenantsfake.As(t.Context(), "a"), tenantsfake.As(t.Context(), "b")
	if _, err := reg.Compose(a, in); err == nil || !strings.Contains(err.Error(), "self-monitoring: it panicked: boom") {
		t.Fatalf("Compose with a template that panics = %v", err)
	}
	fail = false
	if _, err := reg.Compose(a, in); !errors.Is(err, fleettemplates.ErrWithheld) {
		t.Errorf("Compose for the tenant whose breaker is open = %v, want ErrWithheld", err)
	}
	if _, err := reg.Compose(b, in); err != nil {
		t.Errorf("Compose for another tenant = %v", err)
	}
}

// Every string is one literal of the syntax with the value it had, in a list as alone; what is no
// UTF-8 is refused. The name of a member of an object, which the parser keeps as it is written,
// comes back as it was or is refused.
func FuzzEscapeRoundTrip(f *testing.F) {
	for _, s := range []string{"", "/var/log/*.log", `a"b`, `\`, "a\nb\r", "`", "${x}", "\x00\x7f", "\u2028\ufeff", "\U0010ffff", "\xff", "//", "/*", "a.b c"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		parse := func(lit string) ast.Expr {
			file, err := parser.ParseFile("fuzz", []byte("x = "+lit+"\n"))
			if err != nil || len(file.Body) != 1 {
				t.Fatalf("%s does not parse to one statement: %v", lit, err)
			}
			return file.Body[0].(*ast.AttributeStmt).Value
		}
		lit, err := composer.Literal([]any{s, true, int64(-1), 1e300})
		if !utf8.ValidString(s) {
			if err == nil {
				t.Fatalf("Literal(%q) = %s; want it refused", s, lit)
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		list := parse(lit).(*ast.ArrayExpr).Elements
		if value, err := strconv.Unquote(list[0].(*ast.LiteralExpr).Value); err != nil || value != s || len(list) != 4 {
			t.Fatalf("%q came back as %q in a list of %d (%v)", s, value, len(list), err)
		}
		if lit, err = composer.Literal(map[string]any{s: s}); err != nil {
			return
		}
		if fields := parse(lit).(*ast.ObjectExpr).Fields; len(fields) != 1 || fields[0].Name.Name != s {
			t.Fatalf("the name %q came back as %q", s, fields[0].Name.Name)
		}
	})
}
