// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"strings"
	"testing"
)

// The dump says which enabled row covers each capability of a connector pack and which bundle the row came
// from. The signal of a tool is what its config states, else that of the store that it needs, else the word
// in the name of its plugin. A row that waits says so, and one that is off covers nothing.
func TestDumpShowsTheCapabilityCoverage(t *testing.T) {
	mods := mustMods(t, "o/tools: {provides: [tools]}\no/tool-mcp: {needs: [tools]}\no/lines: {needs: [tools, logsQuery]}\no/tool-traces-query: {needs: [tools]}\n"+
		"o/tool-runbook: {needs: [tools]}\no/metrics-http: {provides: [metricsQuery]}\no/logs-http: {provides: [logsQuery]}\no/sender: {}\no/pager: {}\n")
	for id, key := range map[string]string{"o/tool-mcp": "tools", "o/lines": "tools", "o/tool-traces-query": "tools", "o/tool-runbook": "tools", "o/sender": "signals", "o/pager": "oncallProviders"} {
		m := mods[id]
		m.Registers = []string{key}
		mods[id] = m
	}
	bundle := rows("id: tools, plugin: o/tools", "id: far, plugin: o/tool-mcp, config: {signal: metrics}", "id: site, plugin: o/tool-mcp, config: {signal: platform}",
		"id: odd, plugin: o/tool-mcp, config: {signal: weather}", "id: lines, plugin: o/lines", "id: traces, plugin: o/tool-traces-query", "id: off, plugin: o/tool-traces-query, enabled: false",
		"id: runbook, plugin: o/tool-runbook", "id: metrics, plugin: o/metrics-http", "id: sender, plugin: o/sender", "id: pager, plugin: o/pager")
	section := func(bundle string, patches ...string) string {
		_, rest, _ := strings.Cut(RenderDump(Admit(comp(t, bundle, patches...), mods, mustDist(t, ""), nil)), "\n## capability coverage\n")
		section, _, _ := strings.Cut(rest, "\n\n## ")
		return section
	}
	const want = `intake of payloads: sender (bundle:b)
metrics, read by a tool: far (bundle:b)
logs, read by a tool: lines (bundle:b) which waits, see the diagnostics
traces, read by a tool: traces (bundle:b)
profiles, read by a tool: none
platform, read by a tool: site (bundle:b)
other tools: odd (bundle:b), runbook (bundle:b)
metrics, read by the kernel: metrics (bundle:b)
logs, read by the kernel: none
on-call: pager (bundle:b)`
	if got := section(bundle); got != want {
		t.Errorf("the coverage is\n%s\nwant\n%s", got, want)
	}
	if got := section(bundle, "- {id: site, enabled: false}\n- insert: [{id: logs, plugin: o/logs-http}]\n"); !strings.Contains(got, "logs, read by a tool: lines (bundle:b)\n") ||
		!strings.Contains(got, "logs, read by the kernel: logs (patch:patch1.yml)\n") || strings.Contains(got, "platform") {
		t.Errorf("with a logs store the coverage is\n%s", got)
	}
	if got := section(rows("id: metrics, plugin: o/none")); got != "" {
		t.Errorf("a profile with none of these rows has the coverage\n%s", got)
	}
}
