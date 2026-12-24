// SPDX-License-Identifier: Apache-2.0

package commandagent_test

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	row "github.com/mutex-solutions/aiops-platform/plugins/command-agent"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/fake"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "rewrite the help goldens")

// stub provides operations, the one key the row calls besides commands (ADR-061 decision 20).
// Agent records each request and answers a line that names the host: the facts file is that of
// one of tier B, the document refused.yaml is refused, and the binary refuses windows on tier C.
type stub struct {
	operations.Operations

	mu   sync.Mutex
	last operations.AgentRequest
}

func (s *stub) Agent(ctx context.Context, r operations.AgentRequest) ([]operations.AgentConfig, error) {
	s.mu.Lock()
	s.last = r
	s.mu.Unlock()
	if err := operations.AgentForm(r); err != nil {
		return nil, err
	}
	for _, f := range r.Files {
		if filepath.Base(f) == "refused.yaml" {
			return nil, fmt.Errorf("%w: %s: no features document", operations.ErrRefused, f)
		}
	}
	if r.Facts != "" {
		r.Points = []operations.AgentPoint{{Tier: "B", OS: "linux", Arch: "arm64"}}
	}
	var out []operations.AgentConfig
	for _, p := range r.Points {
		c := operations.AgentConfig{AgentPoint: p, Content: fmt.Sprintln(p.Tier, p.OS, p.Arch), Hash: "h"}
		if r.Features != nil {
			c.Features = `{"hostMetrics": {"block": {"enabled": true}, "on": true}}`
		}
		if r.Binary != "" && p.Tier == "C" && p.OS == "windows" {
			c.Refusal = "no such block"
		}
		out = append(out, c)
	}
	return out, ctx.Err()
}

// mountRow mounts s as the provider of operations and the row on a root of its own.
func mountRow(t *testing.T, s *stub) (*kernel.Root, *kernel.Fiber) {
	root := kerneltest.New(t)
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/operations", Provides: []kernel.AnyKey{operations.Key},
		Apply: func(c *kernel.Context, _ any) error { return operations.Key.Provide(c, s) }}))
	return root, root.Plugin(row.Plugin, nil)
}

// MountCommands mounts the row on a root of its own for the obligations of commands, as step 5
// of plugin check does.
func MountCommands(t *testing.T) (conformance.Subject, *kernel.Root) {
	root, f := mountRow(t, &stub{})
	return conformance.Contribution(f, "fixtures"), root
}

// The row keeps the obligations of a command on the cases of its fixtures (ADR-061 decision 5).
func TestObligations(t *testing.T) { conformance.Run(t, MountCommands) }

// The help of each command is the CLI spec (ADR-061 decisions 30 and 90).
func TestHelp(t *testing.T) { conformance.Help(t, MountCommands, *update) }

// For a cluster agent render asks the profile agent-k8s for the features of the one host of its tier,
// which is C where none is given, and prints values. TestTheValuesOfEveryPointOfACluster of
// test/agent holds what they are.
func TestAClusterIsRendered(t *testing.T) {
	s := &stub{}
	root, _ := mountRow(t, s)
	rec, p := fake.New()
	rec.Dir = "/work"
	kerneltest.Mount(root, p)
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	var out, errw bytes.Buffer
	code, _ := rec.Dispatch(t.Context(), strings.Fields("agent render --profile agent-k8s --edge-url https://edge.example.com --cluster prod -f a.yaml"), commands.Streams{Out: &out, Err: &errw})
	if code != 0 || !strings.Contains(out.String(), "edgeUrl: https://edge.example.com\nk8s-monitoring:\n") {
		t.Fatalf("exit %d: %s\n%s", code, errw.String(), out.String())
	}
	if got := s.last; got.Profile != "agent-k8s" || len(got.Features) != 5 || !slices.Equal(got.Files, []string{"/work/a.yaml"}) || !slices.Equal(got.Points, []operations.AgentPoint{{Tier: "C", OS: "linux", Arch: "amd64"}}) {
		t.Errorf("the request is %+v", got)
	}
}

// Each command passes the profile agent-host, the home of the invocation, its environment and
// its paths resolved against the working directory, and agent check asks about every tier and
// system unless some are named.
func TestRequests(t *testing.T) {
	s := &stub{}
	root, _ := mountRow(t, s)
	rec, p := fake.New()
	rec.Dir, rec.Home = "/work", "/home"
	kerneltest.Mount(root, p)
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	at := func(host string) operations.AgentPoint {
		f := strings.Fields(host)
		return operations.AgentPoint{Tier: f[0], OS: f[1], Arch: f[2]}
	}
	for argv, want := range map[string]operations.AgentRequest{
		"agent render -f a.yaml --f /b.json --tier A":             {Files: []string{"/work/a.yaml", "/b.json"}, Points: []operations.AgentPoint{at("A linux amd64")}},
		"agent render --tier B --os windows --arch arm64":         {Points: []operations.AgentPoint{at("B windows arm64")}},
		"agent render --facts facts.env -f a.yaml":                {Files: []string{"/work/a.yaml"}, Facts: "/work/facts.env"},
		"agent check --agent bin/agent --tier B --os linux":       {Binary: "/work/bin/agent", Points: []operations.AgentPoint{at("B linux amd64")}},
		"agent check --agent /agent -f a.yaml --arch arm64":       {Files: []string{"/work/a.yaml"}, Binary: "/agent", Points: []operations.AgentPoint{at("A linux arm64"), at("A windows arm64"), at("B linux arm64"), at("B windows arm64"), at("C linux arm64"), at("C windows arm64")}},
		"agent check --agent /agent --tier C --tier A --os linux": {Binary: "/agent", Points: []operations.AgentPoint{at("C linux amd64"), at("A linux amd64")}},
	} {
		var out, errw bytes.Buffer
		if code, _ := rec.Dispatch(t.Context(), strings.Fields(argv), commands.Streams{Out: &out, Err: &errw}); code == 2 {
			t.Errorf("%s: %s", argv, errw.String())
		}
		got := s.last
		if got.Home != "/home" || got.Profile != "agent-host" || got.Env == nil || got.Progress == nil || !slices.Equal(got.Files, want.Files) ||
			got.Facts != want.Facts || got.Binary != want.Binary || !slices.Equal(got.Points, want.Points) {
			t.Errorf("%s: the request is %+v, want %+v", argv, got, want)
		}
	}
}
