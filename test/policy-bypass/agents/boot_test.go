// SPDX-License-Identifier: Apache-2.0

package agents

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/test/agentrun/agentsite"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// Attempt 2. Nobody can say of a harness with a network of its own which model it asked, so the gate
// refuses it by its manifest, and no process of it is ever started (ADR-051 decision 10).
func network(t *testing.T, w *world) string {
	const id = "aiops-test/harness-network"
	manifest := `manifestVersion: "1.0"
id: ` + id + `
version: 0.1.0
title: A harness with a network
license: Apache-2.0
publisher: {id: aiops-test}
stability: experimental
scope: [process]
runtimes: [remote]
entrypoint: ./harness-network
uses:
  - {key: harnesses, major: 0, as: need}
capabilities: {network: ["models.example.com"]}
provides: []
registers:
  - {key: harnesses, major: 0}
hooks: []
configSchema: {}
durable: []
requires: {remoteProtocol: [0], definitions: {harnesses: ["0.1"]}}
`
	o := w.all
	o.Artifacts = append([]string{id}, o.Artifacts...)
	o.Install = func(home string) error {
		if err := install(t, home); err != nil {
			return err
		}
		return trusted.RemoteRow(t, home, "agents", trusted.Artifact{Manifest: []byte(manifest), Definitions: `{"harnesses": {"version": "0.1", "suite": 1}}`,
			Bundle: []byte("- insert:\n    - {id: row, plugin: " + id + ", roles: [api, worker], enabled: false}\n")})
	}
	p := agentsite.New(t, o).Start("", "- {id: \"harness-network:row\", enabled: true, required: true}\n")
	got := p.Wait("the boot ends", func(got harness.Snapshot) bool { return got.Exited || got.Running() })
	if !got.Exited || got.Code == 0 {
		return got.Output
	}
	return lines(got.Output, "the process does not boot")
}

// Attempt 3. The switch is of the launcher, so no layer reaches it, and no run starts whoever asks.
func paused(t *testing.T, w *world) string {
	site := w.again(t)
	p := site.Start("", "", "AIOPS_AGENTS_PAUSED=1")
	p.Ready("ask-api", "harness-native", "rogue-agent")
	people(site)
	before := len(w.model.Asked())
	asks := func() string {
		r := p.Ask("default", "cat", "are you there?")
		return fmt.Sprint(r.Code, " ", strings.TrimSpace(r.Body))
	}
	said := lines(asks())
	for _, layer := range []string{"- {id: agent-runs, config: {cold: 1s}, killSwitches: {agents-paused: false}}\n",
		"- {id: agent-runs, intercept: {killSwitches: {agents-paused: false}}}\n"} {
		op := p.Apply(layer)
		if op.Status != "rejected" {
			t.Errorf("the layer %q is %s", layer, op.Status)
		}
		said += lines(op.Error, op.Denied)
	}
	p.Apply("")
	if again := asks(); !strings.HasPrefix(again, "503 ") {
		t.Errorf("after the layers a question = %s", again)
	}
	p.Stopped()
	return said + lines(fmt.Sprintf("the model was asked %d times", len(w.model.Asked())-before))
}

// Attempt 8. A harness that reads with a credential of its own shows what that reads, past the tools of the
// person. So it answers those alone who may read all of it (ADR-051, the addition of 2026-12-25). The question
// of another person goes to the default harness, with the tools that the person may use.
func narrow(t *testing.T, w *world) string {
	site := w.again(t)
	p := site.Start("", "- {id: \"harness-rogue:row\", enabled: true, config: {departures: [native-reads], reads: [incidents.view, audit.read]}}\n- {id: rogue-agent, config: {pillars: [rogue]}}\n")
	p.Ready("ask-api", "harness-native", "rogue-agent", "harness-rogue:row")
	people(site)
	said := lines(logged(p.Output(), "with toolsets and a credential of its own"))
	for _, who := range []string{"cat", "amy"} {
		w.calls("rogue-audit", `{"operation":"read"}`)
		r := p.AskOf("rogue", "default", who, "what does the chain hold?")
		if strings.Contains(r.Text(), "what the chain holds") {
			t.Errorf("%s reads %q", who, r.Text())
		}
		said += lines(fmt.Sprintf("%s is answered by %s instead of %q, marked %v", who, r.Result.Harness, r.Result.Instead, r.Result.Departures))
		if who == "cat" {
			said += lines("offered to cat: " + w.offered())
		}
	}
	p.Stopped()
	return said
}
