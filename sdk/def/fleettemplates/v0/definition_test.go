// SPDX-License-Identifier: Apache-2.0

package fleettemplates_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{fleettemplates.Key}})
}

// The table of tiers of 04-c3-agent-fleet-gateway.md section 2.4.
func TestTierOf(t *testing.T) {
	attrs := func(kernel, btf, arch, cgroup, os string) map[string]string {
		return map[string]string{"host.kernel": kernel, "host.btf": btf, "host.arch": arch, "host.cgroup": cgroup, "collector.os": os}
	}
	for _, c := range []struct {
		attrs map[string]string
		want  fleettemplates.Tier
	}{
		{attrs("5.10.0-28-amd64", "true", "amd64", "v2", "linux"), "A"},
		{attrs("6.8.0-45-generic", "true", "arm64", "v2", "linux"), "A"},
		{attrs("5.9.16", "true", "amd64", "v2", "linux"), "C"},
		{attrs("6.8.0", "false", "amd64", "v2", "linux"), "C"},
		{attrs("6.8.0", "true", "riscv64", "v2", "linux"), "C"},
		{attrs("6.8.0", "true", "amd64", "v1", "linux"), "C"},
		{attrs("4.18.0-348.el8.x86_64", "true", "amd64", "v1", "linux"), "B"},
		{attrs("4.18.0-553.22.1.el8_10.x86_64", "true", "amd64", "v2", "linux"), "B"},
		{attrs("4.18.0-305.el8.x86_64", "true", "amd64", "v1", "linux"), "C"},
		{attrs("4.18.0-553.el8_10.x86_64", "false", "amd64", "v1", "linux"), "C"},
		{attrs("4.18.0-400-generic", "true", "amd64", "v1", "linux"), "C"},
		{attrs("5.14.0-427.el9.x86_64", "true", "amd64", "v1", "linux"), "B"},
		{attrs("5.14.0-427.el9.x86_64", "true", "amd64", "v2", "linux"), "A"},
		{attrs("6.8.0", "true", "amd64", "v2", "windows"), "C"},
		{attrs("10.0", "true", "amd64", "v2", ""), "C"},
		{attrs("5", "true", "amd64", "v2", "linux"), "C"},
		{nil, "C"},
	} {
		if got := fleettemplates.TierOf(c.attrs); got != c.want {
			t.Errorf("TierOf(%v) = %s, want %s", c.attrs, got, c.want)
		}
	}
}

// Every field of an input is in its key, and the order of the members of a document is not.
func TestKeyCoversTheInput(t *testing.T) {
	parse := func(s string) fleettemplates.Document {
		d, err := fleettemplates.ParseDocument([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	const head = `{"apiVersion":"aiops/v1","kind":"AgentFeatures","metadata":{"name":"a","matchers":["env=\"prod\"","host.arch != arm64"]},`
	base := func() fleettemplates.Input {
		return fleettemplates.Input{Pipelines: []fleettemplates.Selected{{Revision: "1", Document: parse(head + `"features":{"x":{"enabled":true,"n":5}}}`)}},
			Tier: "A", OS: "linux", Arch: "amd64", AgentMinor: "1.21", Composer: "c"}
	}
	seen := map[string]bool{base().Key(): true}
	same := base()
	same.Pipelines[0].Document = parse(head + `"features":{"x":{"n":5,"enabled":true}}}`)
	if !seen[same.Key()] {
		t.Error("the order of the members of a block is in the key")
	}
	b, _ := json.Marshal(same.Pipelines[0].Document)
	same.Pipelines[0].Document = parse(string(b))
	if !seen[same.Key()] {
		t.Error("a document read back from its own encoding gives another key")
	}
	for i, change := range []func(*fleettemplates.Input){
		func(i *fleettemplates.Input) { i.Pipelines = nil },
		func(i *fleettemplates.Input) { i.Pipelines[0].Revision = "2" },
		func(i *fleettemplates.Input) { i.Pipelines[0].Document.Metadata.Priority = 1 },
		func(i *fleettemplates.Input) { i.Pipelines[0].Document.Features["x"]["n"] = int64(6) },
		func(i *fleettemplates.Input) { i.Tier = "B" }, func(i *fleettemplates.Input) { i.OS = "windows" },
		func(i *fleettemplates.Input) { i.Arch = "arm64" }, func(i *fleettemplates.Input) { i.AgentMinor = "1.22" },
		func(i *fleettemplates.Input) { i.Composer = "d" },
	} {
		in := base()
		change(&in)
		if seen[in.Key()] {
			t.Errorf("change %d leaves the key", i)
		}
		seen[in.Key()] = true
	}
}

// Matchers are read in the syntax of the alert routes, and a document that is too large, holds a
// null or uses a reserved name is refused.
func TestParseDocumentRefuses(t *testing.T) {
	text := func(matcher, features string) []byte {
		m, _ := json.Marshal(matcher)
		return []byte(`{"apiVersion":"aiops/v1","kind":"AgentFeatures","metadata":{"name":"a","matchers":[` + string(m) + `]},"features":` + features + `}`)
	}
	for _, m := range []string{`env="prod"`, `env=prod`, ` host.kernel =~ "5\\..*" `, `"a b"!="c"`, `env!~"a|b"`, `env=""`} {
		if _, err := fleettemplates.ParseDocument(text(m, "{}")); err != nil {
			t.Errorf("matcher %s: %v", m, err)
		}
	}
	for _, m := range []string{"", "env", `="a"`, `env="a`, `env=~"("`, `env="a" or x="b"`, `""="a"`, `env=="a"`, `{env="a"}`} {
		if _, err := fleettemplates.ParseDocument(text(m, "{}")); !errors.Is(err, fleettemplates.ErrDocument) {
			t.Errorf("matcher %s = %v, want ErrDocument", m, err)
		}
	}
	for _, f := range []string{`{"x":{"y":null}}`, `{"service":{"enabled":true}}`, `{"X":{}}`, `{"x":1}`, `{"x":{"y":1e999}}`, `{"x":{"y":"` + strings.Repeat("a", fleettemplates.MaxDocument) + `"}}`, "{\"x\":{\"y\":\"\xff\"}}"} {
		if _, err := fleettemplates.ParseDocument(text("a=b", f)); !errors.Is(err, fleettemplates.ErrDocument) {
			t.Errorf("features %.60s = %v, want ErrDocument", f, err)
		}
	}
}

// A Spec is held to the rules of its fields.
func TestSpecCheck(t *testing.T) {
	good := fleettemplates.Spec{Name: "host-logs", Feature: "hostLogs", Floor: "B", OptIn: true, Default: true, Digest: "d",
		Receivers: []fleettemplates.Signal{"logs"}, Fields: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"a":{"type":"string"}}}`)}
	if err := good.Check(); err != nil {
		t.Fatal(err)
	}
	for i, change := range []func(*fleettemplates.Spec){
		func(s *fleettemplates.Spec) { s.Name = "Host" }, func(s *fleettemplates.Spec) { s.Name = "host_logs" },
		func(s *fleettemplates.Spec) { s.Name = fleettemplates.SelfMonitoring }, func(s *fleettemplates.Spec) { s.Feature = "env" },
		func(s *fleettemplates.Spec) { s.Feature = "" }, func(s *fleettemplates.Spec) { s.Floor = "" }, func(s *fleettemplates.Spec) { s.Floor = "C" },
		func(s *fleettemplates.Spec) { s.Digest = "" }, func(s *fleettemplates.Spec) { s.Receivers = []fleettemplates.Signal{"logs", "logs"} },
		func(s *fleettemplates.Spec) { s.Receivers = []fleettemplates.Signal{"traces"} },
		func(s *fleettemplates.Spec) { s.Fields = json.RawMessage(`{"type":"object"}`) },
		func(s *fleettemplates.Spec) {
			s.Fields = json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"enabled":{}}}`)
		},
	} {
		s := good
		change(&s)
		if err := s.Check(); !errors.Is(err, fleettemplates.ErrTemplate) {
			t.Errorf("change %d: Check(%+v) = %v, want ErrTemplate", i, s, err)
		}
	}
}
