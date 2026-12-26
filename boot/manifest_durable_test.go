// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"strings"
	"testing"
)

func durableManifest(entry string) string {
	return strings.Replace(manifestText("acme/stateful"), "durable: []\n", "durable:\n  - "+entry+"\n", 1)
}

func TestReadManifestAcceptsInProcessDurableEntries(t *testing.T) {
	entries := []string{
		`{kind: schema, version: 1, migrator: false, migrations: [{kind: expand, version: 1}], catalog: "` + strings.Repeat("a", 64) + `", platformTables: []}`,
		`{kind: kv}`,
		`{kind: blob}`,
		`{kind: jobKind, name: work, class: reconcile}`,
		`{kind: secretScope}`,
		`{kind: sidecar, name: engine}`,
		`{kind: external, name: backend}`,
		`{kind: schema, version: 1, migrator: true, line: main, migrations: [{kind: expand, version: 1}], catalog: "` + strings.Repeat("a", 64) + `", platformTables: []}`,
		`{kind: definitionOwned, key: events, name: events_outbox, version: 1, digest: "` + strings.Repeat("a", 64) + `"}`,
	}
	for _, e := range entries {
		for _, mode := range modes {
			m, err := ReadManifest("plugin.yaml", []byte(durableManifest(e)), mode)
			if err != nil {
				t.Errorf("%s, mode %d: %v", e, mode, err)
			} else if len(m.Durable) != 1 {
				t.Errorf("%s: Durable = %#v", e, m.Durable)
			}
		}
	}
}

func TestReadManifestRefusesDurableRules(t *testing.T) {
	for name, entry := range map[string]string{
		"not a mapping":               `x`,
		"unknown kind":                `{kind: later}`,
		"missing fields":              `{kind: jobKind, name: work}`,
		"unknown field":               `{kind: kv, extra: true}`,
		"bad class":                   `{kind: jobKind, name: work, class: later}`,
		"bad version":                 `{kind: schema, version: 0, migrator: false, migrations: [], catalog: "x", platformTables: []}`,
		"bad migration":               `{kind: schema, version: 1, migrator: false, migrations: [{kind: later, version: 1}], catalog: "` + strings.Repeat("a", 64) + `", platformTables: []}`,
		"bad catalog":                 `{kind: schema, version: 1, migrator: false, migrations: [{kind: expand, version: 1}], catalog: x, platformTables: []}`,
		"bad platform":                `{kind: schema, version: 1, migrator: false, migrations: [{kind: expand, version: 1}], catalog: "` + strings.Repeat("a", 64) + `", platformTables: [Bad]}`,
		"schema missing field":        `{kind: schema, version: 1, migrator: false, migrations: [], catalog: "` + strings.Repeat("a", 64) + `"}`,
		"bad migrator":                `{kind: schema, version: 1, migrator: 1, migrations: [], catalog: "` + strings.Repeat("a", 64) + `", platformTables: []}`,
		"bad migrations":              `{kind: schema, version: 1, migrator: false, migrations: [], catalog: "` + strings.Repeat("a", 64) + `", platformTables: []}`,
		"bad migration mapping":       `{kind: schema, version: 1, migrator: false, migrations: [x], catalog: "` + strings.Repeat("a", 64) + `", platformTables: []}`,
		"bad platform list":           `{kind: schema, version: 1, migrator: false, migrations: [{kind: expand, version: 1}], catalog: "` + strings.Repeat("a", 64) + `", platformTables: x}`,
		"unsorted platform":           `{kind: schema, version: 1, migrator: false, migrations: [{kind: expand, version: 1}], catalog: "` + strings.Repeat("a", 64) + `", platformTables: [b, a]}`,
		"bad jobKind name":            `{kind: jobKind, name: Bad, class: reconcile}`,
		"sidecar missing name":        `{kind: sidecar}`,
		"bad sidecar name":            `{kind: sidecar, name: Bad}`,
		"definitionOwned missing key": `{kind: definitionOwned}`,
		"definitionOwned empty key":   `{kind: definitionOwned, key: "", name: events_outbox, version: 1, digest: "` + strings.Repeat("a", 64) + `"}`,
		"definitionOwned key alone":   `{kind: definitionOwned, key: events}`,
		"definitionOwned bad name":    `{kind: definitionOwned, key: events, name: Bad, version: 1, digest: "` + strings.Repeat("a", 64) + `"}`,
		"definitionOwned bad version": `{kind: definitionOwned, key: events, name: events_outbox, version: 0, digest: "` + strings.Repeat("a", 64) + `"}`,
		"definitionOwned bad digest":  `{kind: definitionOwned, key: events, name: events_outbox, version: 1, digest: x}`,
		"migrator without a line":     `{kind: schema, version: 1, migrator: true, migrations: [{kind: expand, version: 1}], catalog: "` + strings.Repeat("a", 64) + `", platformTables: []}`,
		"migrator with a bad line":    `{kind: schema, version: 1, migrator: true, line: Main, migrations: [{kind: expand, version: 1}], catalog: "` + strings.Repeat("a", 64) + `", platformTables: []}`,
		"line without a migrator":     `{kind: schema, version: 1, migrator: false, line: main, migrations: [{kind: expand, version: 1}], catalog: "` + strings.Repeat("a", 64) + `", platformTables: []}`,
		"value parse error":           `{kind: yes}`,
	} {
		for _, mode := range modes {
			_, err := ReadManifest("plugin.yaml", []byte(durableManifest(entry)), mode)
			if err == nil || name != "value parse error" && !strings.Contains(err.Error(), "durable") {
				t.Errorf("%s, mode %d: %v", name, mode, err)
			}
		}
	}
}

// The reader holds the shape of a durable entry of remote code as it does one of in-process
// code, and check 9 judges the kind, so that a refusal names it (ADR-064 decision 26).
func TestReadManifestReadsRemoteDurableEntries(t *testing.T) {
	for entry, want := range map[string]string{
		`{kind: kv}`:          "",
		`{kind: blob}`:        "",
		`{kind: secretScope}`: "",
		`{kind: jobKind, name: work, class: reconcile}`: "",
		`{kind: kv, extra: true}`:                       `unknown field "extra"`,
		`{kind: later}`:                                 `kind "later" is unknown`,
	} {
		for _, mode := range modes {
			m, err := ReadManifest("plugin.yaml", []byte(remoteText("acme/remote", "durable: ["+entry+"]")), mode)
			if want == "" && (err != nil || len(m.Durable) != 1) || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
				t.Errorf("%s, mode %d: %v, %v; want the error %q", entry, mode, m.Durable, err, want)
			}
		}
	}
}

func TestReadManifestInstantiableAllowsOnlyScopedEntries(t *testing.T) {
	for _, e := range []string{`{kind: kv}`, `{kind: blob}`, `{kind: secretScope}`} {
		src := strings.Replace(manifestText("aiops/inst", "instantiable: true", "registers: [{key: echoers, major: 0}]"), "durable: []\n", "durable:\n  - "+e+"\n", 1)
		if _, err := ReadManifest("plugin.yaml", []byte(src), ManifestStrict); err != nil {
			t.Errorf("%s: %v", e, err)
		}
	}
	for _, e := range []string{`{kind: schema, version: 1, migrator: false, migrations: [{kind: expand, version: 1}], catalog: "` + strings.Repeat("a", 64) + `", platformTables: []}`,
		`{kind: jobKind, name: work, class: reconcile}`, `{kind: sidecar, name: engine}`} {
		src := strings.Replace(manifestText("aiops/inst", "instantiable: true", "registers: [{key: echoers, major: 0}]"), "durable: []\n", "durable:\n  - "+e+"\n", 1)
		if _, err := ReadManifest("plugin.yaml", []byte(src), ManifestStrict); err == nil || !strings.Contains(err.Error(), "instantiable") {
			t.Errorf("%s: %v", e, err)
		}
	}
}

// Check 1 admits an external step of in-process code from S7, whose first declarer is
// stack-provisioning (ADR-064 decision 26; ADR-068 decision 30). A sidecar entry still waits
// for its provider, and the refusals of an external step elsewhere stand: of an instantiable
// plugin by check 1 and of remote code by check 9.
func TestCheck1AdmitsAnExternalStep(t *testing.T) {
	if res := runDurableClause(t, durablePlug(`{kind: external, name: logs}`, `{kind: external, name: metrics}`), nil); len(res) != 0 {
		t.Errorf("two external steps: %+v", res)
	}
	if res := runDurableClause(t, durablePlug(`{kind: external, name: logs}`, `{kind: sidecar, name: engine}`), nil); len(res) != 1 || !containsReason(res, `a sidecar entry "engine"`) {
		t.Errorf("a sidecar beside an external step: %+v, want the sidecar refused alone", res)
	}
}
