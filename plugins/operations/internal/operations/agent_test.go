// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	templatesfake "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// agentBox runs an agent profile of two templates, one with a list and a number for its fields.
type agentBox struct {
	launchfake.Box
	t      *testing.T
	runs   []launch.RunRequest
	asked  []launch.AgentRequest
	answer []string
}

type logs struct{}

func (logs) Body(ctx context.Context, v fleettemplates.Values) (string, error) {
	return "files = " + v.Fields["files"] + "\nevery = " + v.Fields["every"], ctx.Err()
}

func (b *agentBox) Run(ctx context.Context, q launch.RunRequest) error {
	b.runs = append(b.runs, q)
	root := kerneltest.New(b.t)
	_, templates := templatesfake.New()
	kerneltest.Mount(root, templates)
	var c *kernel.Context
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/templates", Inject: q.Needs, Apply: func(fc *kernel.Context, _ any) error {
		c = fc
		return errors.Join(
			fleettemplates.Key.Of(fc).Register(fc, fleettemplates.Spec{Name: fleettemplates.SelfMonitoring, Floor: "C", Digest: "1"}, logs{}),
			fleettemplates.Key.Of(fc).Register(fc, fleettemplates.Spec{Name: "host-logs", Feature: "hostLogs", Floor: "C", Digest: "1",
				Fields: []byte(`{"type":"object","additionalProperties":false,"properties":{"files":{"type":"array"},"every":{"type":"integer","default":7}}}`)}, logs{}))
	}}))
	return q.Use(ctx, c)
}

func (b *agentBox) Agent(_ context.Context, q launch.AgentRequest) ([]string, error) {
	b.asked = append(b.asked, q)
	return b.answer, nil
}

func agentFile(t *testing.T, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "features.yaml")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const agentHead = "apiVersion: aiops/v1\nkind: AgentFeatures\nmetadata: {name: one, priority: 3}\n"

// A document in YAML reaches the registry as the JSON of the same values, with every document of
// the request in order and its priority, and the profile runs once for all the hosts, on the home.
func TestAgentReadsYAML(t *testing.T) {
	b := &agentBox{t: t}
	low := strings.Replace(agentHead, "3", "2", 1)
	hosts := []def.AgentPoint{{Tier: "A", OS: "linux", Arch: "amd64"}, {Tier: "C", OS: "windows", Arch: "amd64"}}
	cs, err := Library{Box: b}.Agent(t.Context(), def.AgentRequest{Home: "/home", Profile: "agent-host", Points: hosts, Files: []string{
		agentFile(t, low+"features: {hostLogs: {enabled: false}}\n"),
		agentFile(t, "# a comment\n"+agentHead+"features:\n  hostLogs:\n    enabled: true\n    files: [\"/var/log/*.log\", '/a \"b\"']\n    every: 12\n")}})
	if err != nil || len(cs) != 2 || len(b.runs) != 1 || b.runs[0].Home != "/home" || b.runs[0].Profile != "agent-host" || len(b.asked) != 0 {
		t.Fatalf("%d configurations, %v; %d runs %+v, asked %+v", len(cs), err, len(b.runs), b.runs, b.asked)
	}
	for i, c := range cs {
		if c.AgentPoint != hosts[i] || !strings.Contains(c.Content, `files = ["/var/log/*.log","/a \"b\""]`) || !strings.Contains(c.Content, "every = 12") {
			t.Errorf("configuration %d of %+v:\n%s", i, c.AgentPoint, c.Content)
		}
	}
}

// A document in JSON is read as the API reads it, and a plain date in YAML is the text that it is.
func TestAgentReadsWhatTheAPITakes(t *testing.T) {
	host := []def.AgentPoint{{Tier: "A", OS: "linux", Arch: "amd64"}}
	for text, want := range map[string]string{
		`{"apiVersion": "aiops/v1", "kind": "AgentFeatures", "metadata": {"name": "one"}, "features": {"hostLogs": {"enabled": true, "files": ["/\ud83d\ude00.log"]}}}`: "[\"/\U0001F600.log\"]",
		strings.Replace(agentHead, "one", "2026-01-01", 1) + "features: {hostLogs: {enabled: true, files: [2026-01-02, \"2026-01-03\"]}}\n":                             `["2026-01-02","2026-01-03"]`,
	} {
		cs, err := Library{Box: &agentBox{t: t}}.Agent(t.Context(), def.AgentRequest{Profile: "agent-host", Points: host, Files: []string{agentFile(t, text)}})
		if err != nil || len(cs) != 1 || !strings.Contains(cs[0].Content, "files = "+want) {
			t.Errorf("%s\n= %+v, %v; want the files %s", text, cs, err, want)
		}
	}
}

// What is no features document of the profile is refused with the file that holds it.
func TestAgentRefusals(t *testing.T) {
	host := []def.AgentPoint{{Tier: "A", OS: "linux", Arch: "amd64"}}
	for name, text := range map[string]string{
		"no YAML":                           "features: [",
		"a list":                            "- a\n",
		"no text":                           "",
		"two documents":                     agentHead + "---\n" + agentHead,
		"a key twice":                       agentHead + "features: {hostLogs: {enabled: true}, hostLogs: {enabled: false}}\n",
		"a number as a key":                 agentHead + "features: {1: {enabled: true}}\n",
		"a value that is no JSON":           agentHead + "features: {hostLogs: {enabled: true, every: .inf}}\n",
		"a key that has no template":        agentHead + "features: {runtimeSecurity: {enabled: true}}\n",
		"a field that the template has not": agentHead + "features: {hostLogs: {enabled: true, path: /x}}\n",
		"yes for true":                      agentHead + "features: {hostLogs: {enabled: yes}}\n",
		"a document too large":              agentHead + "#" + strings.Repeat("x", fleettemplates.MaxDocument),
	} {
		f := agentFile(t, text)
		cs, err := Library{Box: &agentBox{t: t}}.Agent(t.Context(), def.AgentRequest{Profile: "agent-host", Points: host, Files: []string{f}})
		if !errors.Is(err, def.ErrRefused) || cs != nil || !strings.Contains(err.Error(), f) {
			t.Errorf("%s: %+v, %v; want ErrRefused that names the file", name, cs, err)
		}
	}
	if _, err := (Library{Box: launchfake.Box{}}).Agent(t.Context(), def.AgentRequest{Profile: "agent-host", Points: host}); !errors.Is(err, launch.ErrNotCarried) {
		t.Errorf("a binary that runs no agent profile: %v, want ErrNotCarried", err)
	}
}

// The agent is asked once, about every configuration, as the version that a fleet serves; an
// answer that leaves one out is no verdict.
func TestAgentAsksTheBinaryOnce(t *testing.T) {
	b := &agentBox{t: t, answer: []string{"", "no"}}
	q := def.AgentRequest{Profile: "agent-host", Binary: "/agent", Points: []def.AgentPoint{{Tier: "A", OS: "linux", Arch: "amd64"}, {Tier: "B", OS: "linux", Arch: "amd64"}}}
	cs, err := Library{Box: b}.Agent(t.Context(), q)
	if err != nil || len(cs) != 2 || cs[0].Refusal != "" || cs[1].Refusal != "no" || len(b.asked) != 1 || b.asked[0].Binary != "/agent" || b.asked[0].Version != agentVersion ||
		!slices.Equal(b.asked[0].Configs, []string{cs[0].Content, cs[1].Content}) {
		t.Errorf("%+v, %v; asked %+v", cs, err, b.asked)
	}
	b.answer = b.answer[:1]
	if cs, err := (Library{Box: b}).Agent(t.Context(), q); err == nil || cs != nil {
		t.Errorf("one answer for two configurations: %+v, %v", cs, err)
	}
}
