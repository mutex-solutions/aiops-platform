// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// The cases of agent render and agent check (0.8; ADR-061 decisions 89 and 90).
const (
	caseAgentConfigs  = "operations.O58 agent render composes each host of a request in order, and the agent judges each"
	caseAgentRefusals = "operations.O59 agent render refuses a document that does not read and a host that no agent runs on"
)

// AgentProfile is the agent profile that the toolbox of a subject runs: its templates take the
// feature key hostLogs, whose configuration is not that of a host with no document.
const AgentProfile = "agent-host"

func (u *user) file(name, text string) string {
	u.t.Helper()
	p := filepath.Join(u.s.Dir, name)
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		u.t.Fatal(err)
	}
	return p
}

func (u *user) agent(r operations.AgentRequest) []operations.AgentConfig {
	u.t.Helper()
	r.Caller, r.Profile = u.caller(), AgentProfile
	cs, err := u.ops.Agent(u.t.Context(), r)
	if err != nil {
		u.t.Fatal(err)
	}
	return cs
}

func agentConfigs(t *testing.T, mount Mount) {
	var bad string
	asked := 0
	u := use(t, mount, Setup{Judge: func(c string) string {
		if asked++; c == bad {
			return "the agent does not take it"
		}
		return ""
	}})
	points := []operations.AgentPoint{{Tier: "C", OS: "windows", Arch: "amd64"}, {Tier: "A", OS: "linux", Arch: "arm64"}, {Tier: "B", OS: "linux", Arch: "amd64"}}
	plain := u.agent(operations.AgentRequest{Points: points})
	seen := map[string]bool{}
	for i, c := range plain {
		sum := sha256.Sum256([]byte(c.Content))
		if len(plain) != len(points) || c.AgentPoint != points[i] || c.Content == "" || c.Hash != hex.EncodeToString(sum[:]) || c.Refusal != "" {
			t.Fatalf("configuration %d of %d is %+v; want that of %+v with its hash", i, len(plain), c, points[i])
		}
		seen[c.Content] = true
	}
	if len(seen) != len(points) || asked != 0 {
		t.Errorf("%d configurations differ, and the agent was asked %d times; want %d, and 0 with no binary", len(seen), asked, len(points))
	}
	if again := u.agent(operations.AgentRequest{Points: points}); !slices.Equal(again, plain) {
		t.Errorf("the same request gives %+v, then %+v", plain, again)
	}

	doc := u.file("features.json", `{"apiVersion": "aiops/v1", "kind": "AgentFeatures", "metadata": {"name": "one", "matchers": ["env=prod"]}, "features": {"hostLogs": {"enabled": false}}}`)
	changed := u.agent(operations.AgentRequest{Files: []string{doc}, Points: points})
	for i, c := range changed {
		if c.Content == plain[i].Content {
			t.Errorf("the document changes nothing on %+v", c.AgentPoint)
		}
	}
	for _, c := range u.agent(operations.AgentRequest{Files: []string{doc}, Points: points, Features: []string{"hostLogs", "none"}}) {
		var got map[string]operations.AgentFeature
		if err := json.Unmarshal([]byte(c.Features), &got); err != nil || len(got) != 1 || got["hostLogs"].On || got["hostLogs"].Block["enabled"] != false {
			t.Errorf("the features on %+v are %q, %v; want hostLogs, which is off", c.AgentPoint, c.Features, err)
		}
	}
	facts := u.file("facts.env", "AIOPS_KERNEL=4.18.0-553.el8_10.x86_64\nAIOPS_BTF=true\nAIOPS_DISTRO=x\nAIOPS_ARCH=amd64\nAIOPS_CGROUP=v1\n")
	if got := u.agent(operations.AgentRequest{Facts: facts}); !slices.Equal(got, plain[2:]) {
		t.Errorf("the facts of a host of tier B give %+v, want %+v", got, plain[2:])
	}

	bad = plain[1].Content
	judged := u.agent(operations.AgentRequest{Points: points, Binary: filepath.Join(u.s.Dir, "agent")})
	for i, c := range judged {
		if (c.Refusal != "") != (i == 1) || c.Content != plain[i].Content {
			t.Errorf("the agent refuses configuration 1 alone, and %d is %+v", i, c)
		}
	}
	if asked != len(points) {
		t.Errorf("the agent judged %d configurations, want %d", asked, len(points))
	}
}

func agentRefusals(t *testing.T, mount Mount) {
	u := use(t, mount, Setup{})
	host := []operations.AgentPoint{{Tier: "A", OS: "linux", Arch: "amd64"}}
	for name, q := range map[string]operations.AgentRequest{
		"no host":                 {},
		"a host and a facts file": {Points: host, Facts: u.file("both.env", "")},
		"an unknown tier":         {Points: []operations.AgentPoint{{Tier: "D", OS: "linux", Arch: "amd64"}}},
		"an unknown system":       {Points: []operations.AgentPoint{{Tier: "A", OS: "plan9", Arch: "amd64"}}},
		"a relative document":     {Points: host, Files: []string{"features.json"}},
		"a relative binary":       {Points: host, Binary: "agent"},
		"a relative facts file":   {Facts: "facts.env"},
		"a relative home":         {Points: host, Home: "home"},
	} {
		q.Caller, q.Profile = u.caller(), AgentProfile
		if cs, err := u.ops.Agent(t.Context(), q); !errors.Is(err, operations.ErrUsage) || cs != nil {
			t.Errorf("%s: %+v, %v; want ErrUsage", name, cs, err)
		}
	}
	doc := u.file("other.json", `{"apiVersion": "aiops/v1", "kind": "Other", "metadata": {"name": "one"}}`)
	for name, q := range map[string]operations.AgentRequest{doc: {Points: host, Files: []string{doc}}, "AIOPS_KERNEL": {Facts: u.file("empty.env", "\n")}} {
		q.Caller, q.Profile = u.caller(), AgentProfile
		if cs, err := u.ops.Agent(t.Context(), q); !errors.Is(err, operations.ErrRefused) || cs != nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %+v, %v; want ErrRefused that names it", name, cs, err)
		}
	}
	if cs, err := u.ops.Agent(t.Context(), operations.AgentRequest{Caller: u.caller(), Profile: AgentProfile, Points: host, Files: []string{filepath.Join(u.s.Dir, "gone.json")}}); err == nil || cs != nil {
		t.Errorf("a document that is not there: %+v, %v", cs, err)
	}
}
