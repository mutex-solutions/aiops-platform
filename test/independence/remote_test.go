// SPDX-License-Identifier: Apache-2.0

package independence

import (
	"context"
	"encoding/json"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/dist"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/test/agentrun/agentsite"
	"github.com/mutex-solutions/aiops-platform/test/internal/proc"
	"github.com/mutex-solutions/aiops-platform/test/remotewire/proxytest"
)

// TestTheReleaseBootsWithoutEachUpstreamBundleOnDSN holds the render of check U4 to the release binary: the
// profile self-host-full without one upstream bundle is ready, the rows that its golden file lists are PENDING,
// and every other row is ACTIVE.
func TestTheReleaseBootsWithoutEachUpstreamBundleOnDSN(t *testing.T) {
	const name = "self-host-full"
	r := load(t)
	p := r.profile(t, name)
	whole, _, err := r.render(name, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, out := range p.Bundles {
		if slices.Contains(own, out) {
			continue
		}
		t.Run(out, func(t *testing.T) {
			is, _ := r.judge(name, p, whole, out)
			less := p
			less.Bundles = slices.DeleteFunc(slices.Clone(p.Bundles), func(b string) bool { return b == out })
			s := start(t, name, less)
			s.states(slices.Collect(maps.Keys(is.Pending))...)
			s.ends()
		})
	}
}

const (
	assets   = "acme/asset-tool"
	question = "Where does web-1 stand?"
	onItsWay = "Which run is on its way?"
	found    = "asset-lookup: [r1]\nweb-1: rack 12, owned by the team shop"
)

// interpreter is the pinned one, which make python-env installs. A test without it skips.
func interpreter(t *testing.T) string {
	t.Helper()
	python := os.Getenv("AIOPS_PYTHON")
	if python == "" {
		t.Skip("AIOPS_PYTHON is unset: the tool runs on the pinned interpreter")
	}
	return python
}

// assetTool is the command that runs the tool in Python as its unit does, which ends with the test binary.
func assetTool(t *testing.T, env []string) *exec.Cmd {
	t.Helper()
	cmd := proc.Command(context.Background(), interpreter(t), "-B", "-m", "acme_asset_tool")
	cmd.Dir, cmd.Env = "testdata/asset-tool", append(env, "PYTHONDONTWRITEBYTECODE=1")
	return cmd
}

// TestThePythonToolPassesItsSuite holds the tool to what its artifact says of itself: its process, behind the
// proxy of the release over mutual TLS, passes the obligations of the definition tools.
func TestThePythonToolPassesItsSuite(t *testing.T) {
	h := proxytest.NewHome(t)
	h.Pair(assets)
	creds, addr := filepath.Join(h.Dir, "remote", "instances", filepath.FromSlash(assets)), h.Ports(t)
	cert, err := os.ReadFile(filepath.Join(creds, "cert.pem"))
	if err != nil {
		t.Fatal(err)
	}
	child, err := proc.Start(assetTool(t, append(os.Environ(), "AIOPS_REMOTE_LISTEN="+addr, "AIOPS_REMOTE_CREDENTIALS="+creds)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { child.Kill(); <-child.Done() })
	if !child.Listening(addr, cert, 20*time.Second) {
		t.Fatal("the tool does not listen")
	}
	h.Line(assets, addr, proxytest.Attempt(1))
	manifest, err := os.ReadFile("testdata/asset-tool/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		k := h.Kernel(t)
		f := k.Root.Plugin(proxytest.Suite(t, manifest), map[string]any{"pillars": []any{"incident"}, "hosts": []any{"web-1: rack 12"}})
		return conformance.Contribution(f, conformance.World{Calls: []tools.InvokeRequest{
			{ID: "1", Name: "asset-lookup", Args: json.RawMessage(`{"host":"web-1"}`)}, {ID: "2", Name: "asset-lookup", Args: json.RawMessage(`{"host":"nobody"}`)}}}), k.Root
	})
}

// installsAssets installs the tool in Python and has the operator enable its row.
func (s *site) installsAssets() {
	s.Helper()
	s.installs(assets, "testdata/asset-tool", `{"tools": {"version": "0.1", "suite": 1}}`, func(env []string) *exec.Cmd { return assetTool(s.T, env) })
	s.edits("", "- {id: \"asset-tool:asset-tool\", config: {hosts: [\"web-1: rack 12, owned by the team shop\"]}}\n")
	s.does("plugin", "enable", "asset-tool:asset-tool", "--profile", s.name)
}

// looksUp is a model that asks for the host web-1 and answers with what the tool said.
func looksUp(_ *http.Request, q *llmproviders.CompletionRequest) llmproviders.Message {
	for _, m := range slices.Backward(q.Messages) {
		if m.Role == llmproviders.Tool {
			return llmproviders.Message{Text: "The tool says: " + m.Text}
		}
	}
	return agentsite.Call("asset-lookup", `{"host":"web-1"}`)
}

// answered holds a run to the answer of the tool in Python by the harness of name.
func (s *site) answered(r run, name string) {
	s.Helper()
	if r.StoppedBy != harnesses.Done || r.Harness != name || r.Instead != "" || !slices.Equal(r.results, []string{found}) || !strings.Contains(r.text, "rack 12, owned by the team shop") {
		s.Fatalf("the run is %+v, says %q and has the results %q; want one of the tool by %s", r.Result, r.text, r.results, name)
	}
}

// TestAPythonToolIsARemotePluginOnDSN: a site of the shipped profile self-host-full installs a tool that its
// author wrote in Python, with no rebuild and no restart: the running process takes the signed artifact and
// enables its row, and the next question to the pillar incident is answered with it. The tool passes the suite
// of its definition in TestThePythonToolPassesItsSuite.
func TestAPythonToolIsARemotePluginOnDSN(t *testing.T) {
	interpreter(t)
	s := start(t, "self-host-full", profile{})
	s.states()
	s.model.Answer(looksUp)
	s.installsAssets()
	s.states()
	s.answered(s.asks("incident"), "harness-native")
	if got := s.column("SELECT object FROM audit_chain.audit_event WHERE action LIKE 'tool%'"); !slices.Equal(got, []string{"asset-lookup"}) {
		t.Errorf("the chain has the calls %q", got)
	}
	s.does("plugin", "disable", "asset-tool:asset-tool", "--profile", s.name)
	if r := s.asks("incident"); slices.Contains(r.results, found) {
		t.Errorf("the tool answers behind the disable: %q", r.results)
	}
	s.does("plugin", "remove", assets, "--profile", s.name)
	s.states()
	s.ends()
}

// patch is what an operator writes to set one field of the config of a shipped row: the config as its bundle has
// it with that field, since a patch replaces the config of a row whole (08-profiles-roadmap-adrs.md section 1.3).
func (s *site) patch(id, field, value string) string {
	s.Helper()
	b, err := fs.ReadFile(dist.Shipped(), "bundles/aiops-pillars-mvp/bundle.yaml")
	s.must(err)
	var items []struct {
		Insert []struct {
			ID     string    `yaml:"id"`
			Config yaml.Node `yaml:"config"`
		} `yaml:"insert"`
	}
	s.must(yaml.Unmarshal(b, &items))
	for _, item := range items {
		for _, row := range item.Insert {
			if row.ID != id {
				continue
			}
			var config map[string]any
			s.must(row.Config.Decode(&config))
			config[field] = value
			text, err := json.Marshal([]any{map[string]any{"id": id, "config": config}}) // which is YAML
			s.must(err)
			return "- " + strings.TrimSuffix(strings.TrimPrefix(string(text), "["), "]") + "\n"
		}
	}
	s.Fatalf("aiops-pillars-mvp has no row %s", id)
	return ""
}

// TestAHarnessIsSwappedLiveAndBackOnDSN: one patch on the field harness of the pillar incident has its runs go
// to the remote reference harness, and without the patch they go back, while the process goes on
// (05-c3-pillars.md section 2.3; 00-decisions.md section 7.2). Each run records which harness ran it and its version, and the
// remote one works with the same tool, that of a plugin in Python, by the callbacks of the kernel. The other
// pillar keeps its harness.
func TestAHarnessIsSwappedLiveAndBackOnDSN(t *testing.T) {
	interpreter(t)
	s := start(t, "self-host-full", profile{})
	s.states()
	s.model.Answer(looksUp)
	s.installsAssets()
	s.installs("example/harness-remote", filepath.Join(agentsite.Repo(), "examples", "harness-remote"),
		`{"harnesses": {"version": "0.1", "suite": 1}, "llm": {"version": "0.1"}, "tools": {"version": "0.1"}}`, func(env []string) *exec.Cmd {
			cmd := proc.Command(context.Background(), program(t, "examples/harness-remote/cmd/harness-remote"))
			cmd.Env = env
			return cmd
		})
	s.does("plugin", "enable", "harness-remote:harness-remote", "--profile", s.name)
	s.states()
	s.answered(s.asks("incident"), "harness-native")

	// A run that is on its way when the harness is swapped ends on the harness that it began with.
	began, goes := make(chan struct{}), make(chan struct{})
	s.model.Answer(func(r *http.Request, q *llmproviders.CompletionRequest) llmproviders.Message {
		if strings.Contains(q.Messages[len(q.Messages)-1].Text, onItsWay) {
			close(began)
			select {
			case <-goes:
			case <-r.Context().Done():
			}
			return llmproviders.Message{Text: "It ended."}
		}
		return looksUp(r, q)
	})
	ended := make(chan string, 1)
	go func() {
		_, text := s.people.At(s.Proc, "default", "ann").Ask("POST /v1/ask", `{"pillar":"incident","question":"`+onItsWay+`"}`)
		ended <- text
	}()
	<-began

	swap := s.patch("pillar-incident", "harness", "harness-remote")
	for _, x := range []struct{ old, text, harness string }{{"", swap, "harness-remote"}, {swap, "", "harness-native"}} {
		s.edits(x.old, x.text)
		s.does("plugin", "enable", "pillar-incident", "--profile", s.name) // which submits the layers
		s.states()
		s.answered(s.asks("incident"), x.harness)
		if r := s.asks("compliance"); r.Harness != "harness-native" {
			t.Errorf("a run of the other pillar is of %q", r.Harness)
		}
		if x.old == "" {
			close(goes)
			if text := <-ended; !strings.Contains(text, "It ended.") {
				t.Errorf("the run that was on its way answers %s", text)
			}
		}
	}
	want := []string{"incident harness-native 0.1.0 done", "incident harness-native 0.1.0 done", "incident harness-remote 0.1.0 done", "compliance harness-native 0.1.0 done", "incident harness-native 0.1.0 done", "compliance harness-native 0.1.0 done"}
	if got := s.column("SELECT concat_ws(' ', pillar, harness, harness_version, stopped_by) || instead FROM agent_runs.run ORDER BY asked_at"); !slices.Equal(got, want) {
		t.Errorf("the runs are recorded as %q, want %q", got, want)
	}
	select {
	case <-s.Exited():
		t.Errorf("the process ended with %d", s.Code())
	default:
	}
	s.ends()
}
