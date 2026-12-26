// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"fmt"
	"slices"
	"strings"
)

// readSignals are what a read tool may cover, as the definition tools names them. The last one is printed
// where a row states it alone: a tool that reads no telemetry store is listed among the other tools.
func readSignals() []string { return []string{"metrics", "logs", "traces", "profiles", "platform"} }

// writeCoverage writes which capability of a connector pack (00-decisions.md section 6.2) which enabled row
// covers, and which bundle or installed artifact each row came from (08-profiles-roadmap-adrs.md section
// 1.5; 07-c4-plugin-sdk.md section 8.4). It is derived from the composition, and there is no descriptor of
// it. A composition of no server, which has none of these rows, has no such section.
func writeCoverage(b *strings.Builder, a Admission) {
	runs, waits := map[string]bool{}, map[string]bool{}
	for _, id := range append(slices.Clone(a.Graph.Active), a.Graph.Scoped...) {
		runs[id] = true
	}
	for _, w := range a.Warnings {
		for _, id := range w.Rows {
			waits[id] = waits[id] || w.Rule == RuleNoProvider
		}
	}
	covers, found := map[string][]string{}, false
	for _, r := range a.Comp.Rows {
		if !runs[r.ID] {
			continue
		}
		ins, _ := r.Provenance.Of(FieldID)
		text, m := fmt.Sprintf("%s (%s)", r.ID, ins.Source), a.Modules[r.Plugin]
		if waits[r.ID] {
			text += " which waits, see the diagnostics"
		}
		add := func(what string) { covers[what], found = append(covers[what], text), true }
		if slices.Contains(m.Registers, "signals") {
			add("payloads")
		}
		if slices.Contains(m.Registers, "tools") {
			add(signalOf(r, m))
		}
		if slices.Contains(m.Registers, "oncallProviders") {
			add("on-call")
		}
		for _, k := range []string{"metricsQuery", "logsQuery"} {
			if slices.Contains(m.Provides, k) {
				add(k)
			}
		}
	}
	if !found {
		return
	}
	b.WriteString("\n## capability coverage\n")
	line := func(name, what string) { fmt.Fprintf(b, "%s: %s\n", name, listOrNone(covers[what])) }
	line("intake of payloads", "payloads")
	for _, s := range readSignals() {
		if s != "platform" || len(covers[s]) > 0 {
			line(s+", read by a tool", s)
		}
	}
	line("other tools", "")
	line("metrics, read by the kernel", "metricsQuery")
	line("logs, read by the kernel", "logsQuery")
	line("on-call", "on-call")
}

// signalOf returns the signal that the tools of a row read: what its config states, as a row of tool-mcp
// does, or else the store whose key the plugin needs, or else the word in the name of the plugin, as
// tool-traces-query has it; "" for a tool of another kind.
func signalOf(r ComposedRow, m ModuleEntry) string {
	for _, f := range r.Config.Map {
		if f.Key == "signal" && slices.Contains(readSignals(), f.Value.Str) {
			return f.Value.Str
		}
	}
	for _, s := range []string{"metrics", "logs"} {
		if slices.Contains(m.Needs, s+"Query") {
			return s
		}
	}
	_, name, _ := strings.Cut(r.Plugin, "/")
	for _, word := range strings.Split(name, "-") {
		if slices.Contains(readSignals(), word) {
			return word
		}
	}
	return ""
}
