// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// fullManifest uses every field of schema 1.0 (ADR-048 decisions 4 to 12), a ${ that
// is text in a value and a key, and a JSON Pointer with an escaped "/".
const fullManifest = `# The hand-written half.
manifestVersion: "1.0"
id: aiops/notifier-webhook
version: 1.2.3-rc.1+build.5
title: Webhook notifier
description: Sends a notification to the ${tenant} webhook.
license: Apache-2.0 OR (MIT WITH Classpath-exception-2.0 AND BSD-3-Clause+)
publisher: {id: aiops, name: The project, url: https://example.org}
source: https://example.org/src
support: {url: https://example.org/issues, email: help@example.org}
stability: preview
scope: [process, tenant]
runtimes: [inproc, remote]
entrypoint: ./notifier-webhook --mode=a
capabilities:
  network: ["config:/endpoint/u~1rl", example.org, "hooks.example.org:8443"]
  secrets: [webhook-url]
integrates:
  - {system: zeta, versions: ">=1.0 <2", tested: ["1.0.0", "1.2.0"], credential: read-only, license: AGPL-3.0-only}
  - {system: alpha, versions: any, tested: ["3"], credential: broader}
# The generated half.
uses:
  - {key: dialer, major: 0, as: need}
  - {key: notifiers, major: 0, as: need}
  - {key: notifiers, major: 1, as: want}
provides:
  - {key: own.ready, major: 0}
  - {key: own.state, major: 0}
registers:
  - {key: notifiers, major: 1}
hooks:
  - {hook: internal/status, stage: default}
  - {hook: reload/operation, stage: default}
  - {hook: reload/operation, stage: late}
configSchema:
  $schema: https://json-schema.org/draft/2020-12/schema
  type: object
  properties:
    endpoint:
      type: object
      properties:
        u/rl: {type: string, default: "${x}"}
        "${k}": {type: string}
    n: {type: integer, minimum: 0, maximum: 2.5}
durable: []
requires:
  pluginApi: "0.2"
  remoteProtocol: [1, 2]
  definitions:
    notifiers: ["0.1", "1.0"]
    reload: ["0.1"]
`

func fullValue() Manifest {
	return Manifest{
		ManifestVersion: "1.0", ID: "aiops/notifier-webhook", Version: "1.2.3-rc.1+build.5", Title: "Webhook notifier",
		Description: "Sends a notification to the ${tenant} webhook.",
		License:     "Apache-2.0 OR (MIT WITH Classpath-exception-2.0 AND BSD-3-Clause+)",
		Publisher:   ManifestPublisher{ID: "aiops", Name: "The project", URL: "https://example.org"},
		Source:      "https://example.org/src",
		Support:     &ManifestSupport{URL: "https://example.org/issues", Email: "help@example.org"},
		Stability:   "preview", Scope: []string{"process", "tenant"}, Runtimes: []string{"inproc", "remote"},
		Entrypoint: "./notifier-webhook --mode=a",
		Capabilities: &ManifestCapabilities{Network: []string{"config:/endpoint/u~1rl", "example.org", "hooks.example.org:8443"},
			Secrets: []string{"webhook-url"}},
		Integrates: []ManifestIntegration{
			{System: "zeta", Versions: ">=1.0 <2", Tested: []string{"1.0.0", "1.2.0"}, Credential: "read-only", License: "AGPL-3.0-only"},
			{System: "alpha", Versions: "any", Tested: []string{"3"}, Credential: "broader"},
		},
		Uses:      []ManifestUse{{"dialer", 0, "need"}, {"notifiers", 0, "need"}, {"notifiers", 1, "want"}},
		Provides:  []ManifestKey{{"own.ready", 0}, {"own.state", 0}},
		Registers: []ManifestKey{{"notifiers", 1}},
		Hooks:     []ManifestHook{{"internal/status", "default"}, {"reload/operation", "default"}, {"reload/operation", "late"}},
		ConfigSchema: map[string]any{"$schema": jsonSchemaDialect, "type": "object", "properties": map[string]any{
			"endpoint": map[string]any{"type": "object", "properties": map[string]any{
				"u/rl": map[string]any{"type": "string", "default": "${x}"}, "${k}": map[string]any{"type": "string"}}},
			"n": map[string]any{"type": "integer", "minimum": int64(0), "maximum": 2.5}}},
		Durable: []any{},
		Requires: ManifestRequires{PluginAPI: "0.2", RemoteProtocol: []int{1, 2},
			Definitions: map[string][]string{"notifiers": {"0.1", "1.0"}, "reload": {"0.1"}}},
	}
}

// A pack with no code carries requires as its whole generated half, and a config:
// pointer of a pack names a property of another plugin's schema (ADR-048 decision 13).
const packManifest = `manifestVersion: "1.0"
id: acme/connector-examplesys
version: 0.1.0
title: Acme connector for Examplesys
license: LicenseRef-acme-1 OR DocumentRef-spdx-tool-1.2:LicenseRef-MIT-Style-2
publisher: {id: acme}
stability: experimental
scope: [process]
runtimes: []
capabilities:
  network: ["config:/endpoint"]
requires:
  definitions: {tools: ["0.1"]}
`

// minimalManifest is a manifest of code with every optional field absent.
const minimalManifest = `manifestVersion: "1.0"
id: test/minimal
version: 0.1.0
title: Minimal
license: Apache-2.0
publisher: {id: test}
stability: experimental
scope: [process]
runtimes: [inproc]
uses: []
provides: []
registers: []
hooks: []
configSchema: {}
durable: []
requires:
  pluginApi: "0.2"
  definitions: {}
`

var modes = []ManifestMode{ManifestLenient, ManifestStrict}

func TestReadManifest(t *testing.T) {
	pack := Manifest{ManifestVersion: "1.0", ID: "acme/connector-examplesys", Version: "0.1.0",
		Title: "Acme connector for Examplesys", License: "LicenseRef-acme-1 OR DocumentRef-spdx-tool-1.2:LicenseRef-MIT-Style-2",
		Publisher: ManifestPublisher{ID: "acme"}, Stability: "experimental", Scope: []string{"process"}, Runtimes: []string{},
		Capabilities: &ManifestCapabilities{Network: []string{"config:/endpoint"}},
		Requires:     ManifestRequires{Definitions: map[string][]string{"tools": {"0.1"}}}}
	minimal := Manifest{ManifestVersion: "1.0", ID: "test/minimal", Version: "0.1.0", Title: "Minimal", License: "Apache-2.0",
		Publisher: ManifestPublisher{ID: "test"}, Stability: "experimental", Scope: []string{"process"}, Runtimes: []string{"inproc"},
		Uses: []ManifestUse{}, Provides: []ManifestKey{}, Registers: []ManifestKey{}, Hooks: []ManifestHook{},
		ConfigSchema: map[string]any{}, Durable: []any{}, Requires: ManifestRequires{PluginAPI: "0.2", Definitions: map[string][]string{}}}
	for _, c := range []struct {
		src  string
		want Manifest
	}{{fullManifest, fullValue()}, {packManifest, pack}, {minimalManifest, minimal}} {
		for _, mode := range modes {
			m, err := ReadManifest("plugin.yaml", []byte(c.src), mode)
			if err != nil {
				t.Fatalf("mode %d: %v", mode, err)
			}
			if !reflect.DeepEqual(m, c.want) {
				t.Errorf("mode %d:\n got %+v\nwant %+v", mode, m, c.want)
			}
		}
	}
}

// At a minor the reader knows an unknown field makes the manifest malformed in both
// modes; at a higher minor the lenient mode ignores it at every depth and the strict
// mode fails (ADR-048 decisions 15 and 24; 07-c4-plugin-sdk.md:120).
func TestReadManifestUnknownFields(t *testing.T) {
	higher := strings.NewReplacer(`manifestVersion: "1.0"`, "manifestVersion: \"1.3\"\nflavour: x",
		"publisher: {id: aiops,", "publisher: {id: aiops, badge: z,",
		"{key: dialer, major: 0, as: need}", "{key: dialer, major: 0, as: need, why: x}",
		"  pluginApi:", "  extra: [1]\n  pluginApi:").Replace(fullManifest)
	m, err := ReadManifest("plugin.yaml", []byte(higher), ManifestLenient)
	want := fullValue()
	want.ManifestVersion = "1.3"
	if err != nil || !reflect.DeepEqual(m, want) {
		t.Fatalf("lenient at 1.3: %v\n got %+v\nwant %+v", err, m, want)
	}
	known := strings.Replace(higher, `"1.3"`, `"1.0"`, 1)
	for _, c := range []struct {
		src  string
		mode ManifestMode
	}{{higher, ManifestStrict}, {known, ManifestStrict}, {known, ManifestLenient}} {
		var e *Error
		if _, err := ReadManifest("plugin.yaml", []byte(c.src), c.mode); !errors.As(err, &e) || e.Rule != RuleUnknownField {
			t.Errorf("mode %d: %v", c.mode, err)
		}
	}
	if _, err := ReadManifest("plugin.yaml", []byte(strings.Replace(fullManifest, `"1.0"`, `"1.3"`, 1)), ManifestStrict); err != nil {
		t.Errorf("strict at 1.3 with known fields only: %v", err)
	}
	// An unknown field that the lenient mode ignores at a higher minor still holds the
	// YAML rules of every reading (ADR-048 decision 3), at any depth.
	at11 := strings.Replace(minimalManifest, `"1.0"`, `"1.1"`, 1)
	for _, c := range []struct {
		future string
		rule   Rule
	}{
		{"future: &a {x: 1}\nfuture2: *a\n", RuleAlias},
		{"future: [1, &b {x: 1}]\n", RuleAlias},
		{"future: !!binary aGVsbG8=\n", RuleTag},
		{"future: {<<: {a: 1}, b: 2}\n", RuleAlias},
		{"future: {a: 1, a: 2}\n", RuleDuplicateKey},
		{"future: {a: yes}\n", RuleType},
		{"future: 0x1F\n", RuleType},
		{"future: " + strings.Repeat("[", MaxDepth+1) + strings.Repeat("]", MaxDepth+1) + "\n", RuleLimit},
	} {
		var e *Error
		_, err := ReadManifest("plugin.yaml", []byte(at11+c.future), ManifestLenient)
		if !errors.As(err, &e) || e.Rule != c.rule {
			t.Errorf("lenient at 1.1 with %q: %v, want rule %s", c.future, err, c.rule)
		}
	}
	if _, err := ReadManifest("plugin.yaml", []byte(at11+"future: {a: [1, x], b: \"${x}\"}\n"), ManifestLenient); err != nil {
		t.Errorf("lenient at 1.1 with a well-formed unknown field: %v", err)
	}
}

// Every rule of ADR-048 decision 3 holds in both modes, and check 1 denies a manifest
// that breaks one (ADR-048 decision 24).
func TestReadManifestRefusals(t *testing.T) {
	type refusal struct {
		name, base string
		edits      []string // old, new, ...
		rule       Rule
		want       string
	}
	full := func(name string, rule Rule, want string, edits ...string) refusal {
		return refusal{name, fullManifest, edits, rule, want}
	}
	minimal := func(name string, rule Rule, want string, edits ...string) refusal {
		return refusal{name, minimalManifest, edits, rule, want}
	}
	cases := []refusal{
		{"too large", strings.Repeat("#", MaxFileBytes+1), nil, RuleLimit, "larger than"},
		{"not YAML", "a: [\n", nil, RuleSyntax, ""},
		{"not a mapping", "- a\n", nil, RuleType, "must be a mapping"},
		{"no manifestVersion", "id: a/b\n", nil, RuleManifest, "states manifestVersion"},
		full("a number for manifestVersion", RuleType, "must be a string", `manifestVersion: "1.0"`, "manifestVersion: 1.0"),
		full("no minor", RuleManifest, `is not "<major>.<minor>"`, `manifestVersion: "1.0"`, `manifestVersion: "1"`),
		full("an unknown major", RuleManifest, "major 2 is unknown", `manifestVersion: "1.0"`, `manifestVersion: "2.0"`),
		full("no title", RuleManifest, "states title", "title: Webhook notifier\n", ""),
		full("id", RuleManifest, `id "aiops/Notifier" is not valid`, "id: aiops/notifier-webhook", "id: aiops/Notifier"),
		full("version", RuleManifest, "version", "version: 1.2.3-rc.1+build.5", "version: v1.2.3"),
		full("title of two lines", RuleManifest, "title", "title: Webhook notifier", `title: "Webhook\nnotifier"`),
		full("license grammar", RuleManifest, "license", "license: Apache-2.0 OR", "license: Apache-2.0 or"),
		full("license reference under aiops", RuleManifest, "reserved owner aiops", "license: Apache-2.0 OR", "license: LicenseRef-x OR"),
		full("publisher.id", RuleManifest, `publisher.id "acme" is not "aiops"`, "{id: aiops,", "{id: acme,"),
		full("no publisher.id", RuleManifest, "publisher states id", "{id: aiops, name", "{name"),
		full("source", RuleManifest, "source", "source: https://example.org/src", "source: example.org/src"),
		full("empty support", RuleManifest, "support states url or email", "support: {url: https://example.org/issues, email: help@example.org}", "support: {}"),
		full("stability", RuleManifest, "stability", "stability: preview", "stability: beta"),
		full("empty scope", RuleManifest, "scope holds", "scope: [process, tenant]", "scope: []"),
		full("unsorted scope", RuleManifest, "scope is a set", "scope: [process, tenant]", "scope: [tenant, process]"),
		full("scope twice", RuleManifest, "scope is a set", "scope: [process, tenant]", "scope: [tenant, tenant]"),
		full("runtimes not a list", RuleType, "runtimes must be a list", "runtimes: [inproc, remote]", "runtimes: inproc"),
		full("network port", RuleManifest, "capabilities.network entry", ":8443", ":0"),
		full("secret name", RuleManifest, "capabilities.secrets entry", "[webhook-url]", `["webhook url"]`),
		full("pointer to no property", RuleManifest, "names no property", "u~1rl", "url"),
		full("system twice", RuleManifest, `system "zeta" twice`, "system: alpha", "system: zeta"),
		full("nothing tested", RuleManifest, "at least one tested version", `tested: ["3"]`, "tested: []"),
		full("no credential", RuleManifest, "states credential", ", credential: broader}", "}"),
		full("broader under contrib", RuleManifest, "contrib declares no credential: broader",
			"id: aiops/", "id: contrib/", "{id: aiops,", "{id: contrib,"),
		full("integrates license", RuleManifest, "integrates license", "license: AGPL-3.0-only", "license: AGPL 3"),
		full("a pack with uses", RuleManifest, "a pack with no code carries no uses", "runtimes: [inproc, remote]", "runtimes: []"),
		full("code with no hooks", RuleManifest, "a manifest of code states hooks",
			"hooks:\n  - {hook: internal/status, stage: default}\n  - {hook: reload/operation, stage: default}\n  - {hook: reload/operation, stage: late}\n", ""),
		full("unsorted uses", RuleManifest, "uses is a set", "{key: dialer,", "{key: zz,"),
		full("a use twice", RuleManifest, "uses is a set", "{key: notifiers, major: 1, as: want}", "{key: notifiers, major: 0, as: want}"),
		full("as", RuleManifest, "uses as", "as: want", "as: maybe"),
		full("negative major", RuleType, "non-negative integer", "{key: dialer, major: 0,", "{key: dialer, major: -1,"),
		full("major as a string", RuleType, "non-negative integer", "{key: dialer, major: 0,", `{key: dialer, major: "0",`),
		full("a use with no as", RuleManifest, "an entry of uses states as", "{key: dialer, major: 0, as: need}", "{key: dialer, major: 0}"),
		full("a use not a mapping", RuleType, "an entry of uses must be a mapping", "{key: dialer, major: 0, as: need}", "dialer"),
		full("a key name", RuleManifest, "provides key", "{key: own.ready", `{key: "own ready"`),
		full("a key twice", RuleManifest, "provides is a set", "{key: own.state", "{key: own.ready"),
		full("a hook name", RuleManifest, "hooks hook", "{hook: internal/status", `{hook: "/status"`),
		full("a stage name", RuleManifest, "hooks stage", "stage: late", `stage: "la te"`),
		full("instantiable with provides", RuleManifest, "instantiable", "durable: []", "durable: []\ninstantiable: true"),
		full("remoteProtocol unsorted", RuleManifest, "requires.remoteProtocol is a set", "[1, 2]", "[2, 1]"),
		full("duplicate key", RuleDuplicateKey, "", "title: Webhook notifier", "title: Webhook notifier\ntitle: Again"),
		full("anchor", RuleAlias, "", "scope: [process, tenant]", "scope: &s [process, tenant]"),
		full("tag", RuleTag, "", "title: Webhook notifier", "title: !!str Webhook notifier"),
		full("a ${ key is a field name", RuleUnknownField, `"${x}"`, "title: Webhook notifier", "title: Webhook notifier\n${x}: y"),
		minimal("configSchema not a mapping", RuleManifest, "configSchema must be a mapping", "configSchema: {}", "configSchema: []"),
		minimal("configSchema dialect", RuleManifest, "names $schema", "configSchema: {}", "configSchema: {type: object}"),
		minimal("configSchema value", RuleType, "ambiguous", "configSchema: {}", "configSchema: {a: yes}"),
		minimal("a durable entry not a mapping", RuleManifest, "an entry of durable must be a mapping", "durable: []", "durable: [x]"),
		minimal("durable not a list", RuleType, "durable must be a list", "durable: []", "durable: {}"),
		minimal("pluginApi", RuleManifest, "requires.pluginApi", `pluginApi: "0.2"`, `pluginApi: "0.2.1"`),
		minimal("no pluginApi", RuleManifest, "pluginApi exactly when runtimes holds inproc", `  pluginApi: "0.2"`+"\n", ""),
		minimal("no remoteProtocol", RuleManifest, "remoteProtocol exactly when runtimes holds remote", "[inproc]", "[inproc, remote]"),
		minimal("an empty remoteProtocol without remote", RuleManifest, "remoteProtocol exactly when runtimes holds remote",
			`  pluginApi: "0.2"`, "  pluginApi: \"0.2\"\n  remoteProtocol: []"),
		minimal("an empty remoteProtocol with remote", RuleManifest, "remoteProtocol exactly when runtimes holds remote",
			"[inproc]", "[inproc, remote]", `  pluginApi: "0.2"`, "  pluginApi: \"0.2\"\n  remoteProtocol: []"),
		minimal("no definitions", RuleManifest, "requires states definitions", "  definitions: {}\n", ""),
		minimal("no requires", RuleManifest, "a manifest states requires", "requires:\n  pluginApi: \"0.2\"\n  definitions: {}\n", ""),
		minimal("definitions not a mapping", RuleType, "requires.definitions must be a mapping", "definitions: {}", "definitions: []"),
		minimal("definition name", RuleManifest, "not a definition name", "definitions: {}", `definitions: {Bad_Name: ["0.1"]}`),
		minimal("definition versions unsorted", RuleManifest, "is a set", "definitions: {}", `definitions: {a: ["1.0", "0.1"]}`),
		minimal("definition with no version", RuleManifest, "names no version", "definitions: {}", "definitions: {a: []}"),
		minimal("definition version", RuleManifest, "version", "definitions: {}", `definitions: {a: ["x"]}`),
		minimal("instantiable outside aiops", RuleManifest, "instantiable", "runtimes: [inproc]", "runtimes: [inproc]\ninstantiable: true"),
		minimal("instantiable not a boolean", RuleType, "instantiable must be true or false", "runtimes: [inproc]", "runtimes: [inproc]\ninstantiable: \"yes\""),
	}
	for _, c := range cases {
		src := c.base
		if len(c.edits) > 0 {
			src = strings.NewReplacer(c.edits...).Replace(c.base)
			if src == c.base {
				t.Fatalf("%s: the edit changed nothing", c.name)
			}
		}
		for _, mode := range modes {
			_, err := ReadManifest("plugin.yaml", []byte(src), mode)
			var e *Error
			if !errors.As(err, &e) || e.Rule != c.rule || !strings.Contains(e.Msg, c.want) {
				t.Errorf("%s, mode %d: %v", c.name, mode, err)
			}
		}
	}
}

func TestSPDX(t *testing.T) {
	for s, want := range map[string][2]bool{ // {ok, ref}
		"MIT":                                    {true, false},
		"MIT+":                                   {true, false},
		"((MIT OR Apache-2.0)) AND BSD-3-Clause": {true, false},
		"GPL-2.0-only WITH Classpath-exception-2.0": {true, false},
		"LicenseRef-x":                      {true, true},
		"DocumentRef-d:LicenseRef-x WITH e": {true, true},
		"":                                  {false, false},
		"MIT and Apache-2.0":                {false, false},
		"MIT OR":                            {false, false},
		"(MIT":                              {false, false},
		"MIT)":                              {false, false},
		"AND":                               {false, false},
		"MIT WITH":                          {false, false},
		"MIT WITH (":                        {false, false},
		"MIT++":                             {false, false},
		"M!T":                               {false, false},
		"LicenseRef-x+":                     {false, true},
		"DocumentRef-d:MIT":                 {false, false},
		"Doc:LicenseRef-x":                  {false, false},
		"DocumentRef-:LicenseRef-x":         {false, false},
	} {
		if ok, ref := spdx(s); ok != want[0] || ref != want[1] {
			t.Errorf("spdx(%q) = %v, %v", s, ok, ref)
		}
	}
}

func TestManifestForms(t *testing.T) {
	for s, want := range map[string]bool{
		"example.org": true, "a.b-c.example:65535": true, "LOCALHOST": true, "config:/a": true, "config:/a~0b~1c": true,
		strings.Repeat("a.", 126) + "a": true, strings.Repeat("a.", 127) + "aa": false, strings.Repeat("a", 64) + ".org": false,
		"": false, "example.org:": false, "example.org:0": false, "example.org:08": false, "example.org:65536": false,
		"-a.org": false, "a-.org": false, "a..org": false, "ex ample.org": false, "config:a": false, "config:/a~2": false,
	} {
		if okNetwork(s) != want {
			t.Errorf("okNetwork(%q) = %v", s, !want)
		}
	}
	for s, want := range map[string]bool{"a/b-c": true, "a1/b2": true, "a": false, "a/B": false, "a/b--c": false, "a/-b": false, "1a/b": false} {
		if okManifestID(s) != want {
			t.Errorf("okManifestID(%q) = %v", s, !want)
		}
	}
	if keys, ok := pointer("/a~01/~1"); !ok || !reflect.DeepEqual(keys, []string{"a~1", "/"}) {
		t.Errorf("pointer = %q, %v", keys, ok)
	}
	schema := fullValue().ConfigSchema
	for p, want := range map[string]bool{"/endpoint/u~1rl": true, "/n": true, "/n/x": false, "/zz": false} {
		if schemaHas(schema, p) != want {
			t.Errorf("schemaHas(%q) = %v", p, !want)
		}
	}
	for s, want := range map[string]bool{"1.0": true, "0.12": true, "01.0": false, "1.": false, "1.0.0": false} {
		if _, _, ok := majorMinor(s); ok != want {
			t.Errorf("majorMinor(%q) = %v", s, ok)
		}
	}
}

// A module entry is filled from the manifest (ADR-048 decision 18): provides, uses by
// as, hooks by hook and stage, and the volatile paths of configSchema, the subschemas
// marked x-aiops-volatile, with "*" for a list item or a map value (ADR-048 decision
// 9). The ordinal of a stage is served data, so it is 0.
func TestManifestEntry(t *testing.T) {
	const src = `manifestVersion: "1.0"
id: aiops/example
version: 0.1.0
title: Example
license: Apache-2.0
publisher: {id: aiops}
stability: experimental
scope: [process]
runtimes: [inproc]
uses:
  - {key: logger, major: 0, as: need}
  - {key: store, major: 0, as: need}
  - {key: store, major: 1, as: want}
provides:
  - {key: own, major: 0}
registers: []
hooks:
  - {hook: internal/status, stage: default}
  - {hook: reload/operation, stage: default}
  - {hook: reload/operation, stage: late}
configSchema:
  $schema: https://json-schema.org/draft/2020-12/schema
  type: object
  additionalProperties: false
  properties:
    note: {type: string, x-aiops-volatile: true}
    plain: {type: integer}
    off: {type: string, x-aiops-volatile: false}
    rules:
      type: array
      items:
        type: object
        properties:
          url: {type: string, x-aiops-volatile: true, x-aiops-tenant: true}
    windows:
      type: object
      additionalProperties: {type: string, x-aiops-volatile: true}
durable: []
requires:
  pluginApi: "0.2"
  definitions: {}
`
	m, err := ReadManifest("plugin.yaml", []byte(src), ManifestLenient)
	if err != nil {
		t.Fatal(err)
	}
	want := ModuleEntry{ID: "aiops/example", Release: "0.1.0", Scope: []string{"process"}, Provides: []string{"own"}, Needs: []string{"logger", "store"}, Wants: []string{"store"},
		Hooks: []HookDecl{{Hook: "internal/status", StageName: "default"}, {Hook: "reload/operation", StageName: "default"},
			{Hook: "reload/operation", StageName: "late"}},
		Volatile: []string{"config.note", "config.rules.*.url", "config.windows.*"}, Schema: m.ConfigSchema}
	if got := m.Entry(); !reflect.DeepEqual(got, want) || got.Schema["additionalProperties"] != false {
		t.Fatalf("entry\n got %+v\nwant %+v", got, want)
	}
	if got := volatilePaths(m.Entry().Volatile); !reflect.DeepEqual(got, []string{"note", "rules.*.url", "windows.*"}) {
		t.Fatalf("catalog paths %q", got)
	}
	// A plugin written with kernel.Define has the schema {} and no volatile path.
	if e := (Manifest{ID: "aiops/loader", ConfigSchema: map[string]any{}}).Entry(); e.Volatile != nil || e.ID != "aiops/loader" {
		t.Fatalf("entry of {} %+v", e)
	}
}

// withEntrypoint writes entrypoint: e on the line after runtimes of the manifest m, or
// in the place of the entrypoint that m holds.
func withEntrypoint(m, e string) string {
	if i := strings.Index(m, "\nentrypoint: "); i >= 0 {
		return m[:i+1] + "entrypoint: " + e + m[i+1+strings.Index(m[i+1:], "\n"):]
	}
	i := strings.Index(m, "\nruntimes: ")
	j := i + 1 + strings.Index(m[i+1:], "\n")
	return m[:j+1] + "entrypoint: " + e + "\n" + m[j+1:]
}

// The fields of remote code under check 1 (ADR-048 decisions 28, 29, 39 and 43):
// entrypoint is present exactly when runtimes holds remote, is written after runtimes,
// and is one string of at most 16 words of at most 128 bytes each, separated by single
// spaces, each of ASCII letters, digits and _ . / - : =, the first beginning with a
// letter, a digit, . or /; ReadManifest returns it. Every manifest holds each segment of
// its id to 128 bytes, and instantiable: true is valid only beside inproc. The reader
// holds them in both modes, so check 1 denies a breach at every entry point.
func TestReadManifestRemoteFields(t *testing.T) {
	remote := manifestText("acme/echo", "runtimes: [remote]", "requires: {remoteProtocol: [0], definitions: {}}")
	none := manifestText("acme/echo", "runtimes: [remote]", "requires: {remoteProtocol: [0], definitions: {}}", "entrypoint: -")
	words := func(n, size int) string {
		return strings.TrimSpace(strings.Repeat("./"+strings.Repeat("a", size-2)+" ", n))
	}
	t.Run("entrypoint", func(t *testing.T) {
		for _, e := range []string{"./echo-remote", `"runner -m acme_echo"`, `"/bin/echo -m=x a:b_c.d"`, `"9lives"`, `"` + words(16, 128) + `"`} {
			for _, mode := range modes {
				m, err := ReadManifest("plugin.yaml", []byte(withEntrypoint(remote, e)), mode)
				if err != nil || m.Summary().Entrypoint != strings.Trim(e, `"`) {
					t.Errorf("entrypoint %s, mode %d: %v, %q", e, mode, err, m.Summary().Entrypoint)
				}
			}
		}
		for name, src := range map[string]string{
			"remote with none":        none,
			"inproc with one":         withEntrypoint(manifestText("acme/echo"), "./echo"),
			"written before runtimes": strings.Replace(none, "scope: [process]\n", "entrypoint: ./echo-remote\nscope: [process]\n", 1),
			"empty":                   withEntrypoint(remote, `""`),
			"a leading space":         withEntrypoint(remote, `" ./x"`),
			"a trailing space":        withEntrypoint(remote, `"./x "`),
			"two spaces":              withEntrypoint(remote, `"./x  y"`),
			"a tab":                   withEntrypoint(remote, `"./x\ty"`),
			"a quote":                 withEntrypoint(remote, `"./x 'y'"`),
			"a dollar":                withEntrypoint(remote, `"./x $HOME"`),
			"a backslash":             withEntrypoint(remote, `"./x a\\b"`),
			"a percent":               withEntrypoint(remote, `"./x 100%"`),
			"a letter not ASCII":      withEntrypoint(remote, `"./é"`),
			"a first word of -":       withEntrypoint(remote, `"-x"`),
			"a first word of _":       withEntrypoint(remote, `"_x"`),
			"17 words":                withEntrypoint(remote, `"`+words(17, 4)+`"`),
			"a word of 129 bytes":     withEntrypoint(remote, words(1, 129)),
			"a list":                  withEntrypoint(remote, "[./x]"),
		} {
			for _, mode := range modes {
				if _, err := ReadManifest("plugin.yaml", []byte(src), mode); err == nil || !strings.Contains(err.Error(), "entrypoint") {
					t.Errorf("%s, mode %d: %v", name, mode, err)
				}
			}
		}
	})
	t.Run("an id segment over 128 bytes", func(t *testing.T) {
		long := strings.Repeat("a", 129)
		for _, id := range []string{"acme/" + long, long + "/echo"} {
			if _, err := ReadManifest("plugin.yaml", []byte(manifestText(id)), ManifestLenient); err == nil || !strings.Contains(err.Error(), "128 bytes") {
				t.Errorf("id %s: %v", id, err)
			}
		}
		if _, err := ReadManifest("plugin.yaml", []byte(manifestText("acme/"+long[1:])), ManifestStrict); err != nil {
			t.Errorf("a segment of 128 bytes: %v", err)
		}
	})
	t.Run("instantiable without inproc", func(t *testing.T) {
		src := withEntrypoint(manifestText("aiops/inst", "instantiable: true", "registers: [{key: echoers, major: 0}]", "runtimes: [remote]",
			"requires: {remoteProtocol: [0], definitions: {}}"), "./inst")
		for _, mode := range modes {
			if _, err := ReadManifest("plugin.yaml", []byte(src), mode); err == nil || !strings.Contains(err.Error(), "instantiable: true") ||
				!strings.Contains(err.Error(), "inproc") {
				t.Errorf("mode %d: %v", mode, err)
			}
		}
	})
}

// ManifestSummary.Manifest is the whole manifest as read, in the form of G4-D43
// (ADR-048 decision 41; ADR-061 decision 47, its note of 2026-12-11): the keys as
// plugin.yaml names them, an absent optional field left out — an empty string reads as
// absent — the sets as read and configSchema as parsed. The case holds boot's one
// writer to every field of schema 1.0, to a manifest of code with every optional field
// absent, and to a pack.
func TestManifestSummaryJSON(t *testing.T) {
	read := func(name, src string) Manifest {
		t.Helper()
		m, err := ReadManifest(name, []byte(src), ManifestStrict)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return m
	}
	var got map[string]any
	if err := json.Unmarshal(fullValue().Summary().Manifest, &got); err != nil {
		t.Fatalf("the manifest as read is no JSON object: %v (%s)", err, fullValue().Summary().Manifest)
	}
	want := map[string]any{
		"manifestVersion": "1.0",
		"id":              "aiops/notifier-webhook",
		"version":         "1.2.3-rc.1+build.5",
		"title":           "Webhook notifier",
		"description":     "Sends a notification to the ${tenant} webhook.",
		"license":         "Apache-2.0 OR (MIT WITH Classpath-exception-2.0 AND BSD-3-Clause+)",
		"publisher":       map[string]any{"id": "aiops", "name": "The project", "url": "https://example.org"},
		"source":          "https://example.org/src",
		"support":         map[string]any{"url": "https://example.org/issues", "email": "help@example.org"},
		"stability":       "preview",
		"scope":           []any{"process", "tenant"},
		"runtimes":        []any{"inproc", "remote"},
		"entrypoint":      "./notifier-webhook --mode=a",
		"capabilities": map[string]any{
			"network": []any{"config:/endpoint/u~1rl", "example.org", "hooks.example.org:8443"},
			"secrets": []any{"webhook-url"}},
		"integrates": []any{
			map[string]any{"system": "zeta", "versions": ">=1.0 <2", "tested": []any{"1.0.0", "1.2.0"}, "credential": "read-only", "license": "AGPL-3.0-only"},
			map[string]any{"system": "alpha", "versions": "any", "tested": []any{"3"}, "credential": "broader"}},
		"uses": []any{
			map[string]any{"key": "dialer", "major": 0.0, "as": "need"},
			map[string]any{"key": "notifiers", "major": 0.0, "as": "need"},
			map[string]any{"key": "notifiers", "major": 1.0, "as": "want"}},
		"provides":  []any{map[string]any{"key": "own.ready", "major": 0.0}, map[string]any{"key": "own.state", "major": 0.0}},
		"registers": []any{map[string]any{"key": "notifiers", "major": 1.0}},
		"hooks": []any{
			map[string]any{"hook": "internal/status", "stage": "default"},
			map[string]any{"hook": "reload/operation", "stage": "default"},
			map[string]any{"hook": "reload/operation", "stage": "late"}},
		"configSchema": map[string]any{
			"$schema": jsonSchemaDialect, "type": "object",
			"properties": map[string]any{
				"endpoint": map[string]any{"type": "object", "properties": map[string]any{
					"u/rl": map[string]any{"type": "string", "default": "${x}"},
					"${k}": map[string]any{"type": "string"}}},
				"n": map[string]any{"type": "integer", "minimum": 0.0, "maximum": 2.5}}},
		"durable": []any{},
		"requires": map[string]any{"pluginApi": "0.2", "remoteProtocol": []any{1.0, 2.0},
			"definitions": map[string]any{"notifiers": []any{"0.1", "1.0"}, "reload": []any{"0.1"}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the manifest as read of every field:\ngot  %v\nwant %v", got, want)
	}

	var minimal map[string]any
	if err := json.Unmarshal(read("minimal", minimalManifest).Summary().Manifest, &minimal); err != nil {
		t.Fatalf("the minimal manifest as read is no JSON object: %v", err)
	}
	wantMinimal := map[string]any{
		"manifestVersion": "1.0", "id": "test/minimal", "version": "0.1.0", "title": "Minimal",
		"license": "Apache-2.0", "publisher": map[string]any{"id": "test"}, "stability": "experimental",
		"scope": []any{"process"}, "runtimes": []any{"inproc"},
		"uses": []any{}, "provides": []any{}, "registers": []any{}, "hooks": []any{},
		"configSchema": map[string]any{}, "durable": []any{},
		"requires": map[string]any{"pluginApi": "0.2", "definitions": map[string]any{}},
	}
	if !reflect.DeepEqual(minimal, wantMinimal) {
		t.Errorf("the manifest as read with every optional field absent:\ngot  %v\nwant %v", minimal, wantMinimal)
	}

	// An empty optional string reads as absent, so it is left out of the form.
	empty := read("empty", strings.ReplaceAll(minimalManifest, "title: Minimal", "title: Minimal\ndescription: \"\"\nsource: \"\"")).Summary()
	var got2 map[string]any
	if err := json.Unmarshal(empty.Manifest, &got2); err != nil {
		t.Fatalf("the manifest with empty optional strings is no JSON object: %v", err)
	}
	if _, ok := got2["description"]; ok {
		t.Errorf("an empty description is written: %s", empty.Manifest)
	}
	if _, ok := got2["source"]; ok {
		t.Errorf("an empty source is written: %s", empty.Manifest)
	}

	pack := read("pack", packManifest)
	var got3 map[string]any
	if err := json.Unmarshal(pack.Summary().Manifest, &got3); err != nil {
		t.Fatalf("the pack as read is no JSON object: %v", err)
	}
	wantPack := map[string]any{
		"manifestVersion": "1.0", "id": "acme/connector-examplesys", "version": "0.1.0",
		"title":     "Acme connector for Examplesys",
		"license":   "LicenseRef-acme-1 OR DocumentRef-spdx-tool-1.2:LicenseRef-MIT-Style-2",
		"publisher": map[string]any{"id": "acme"}, "stability": "experimental", "scope": []any{"process"},
		"runtimes":     []any{},
		"capabilities": map[string]any{"network": []any{"config:/endpoint"}},
		"requires":     map[string]any{"definitions": map[string]any{"tools": []any{"0.1"}}},
	}
	if !reflect.DeepEqual(got3, wantPack) {
		t.Errorf("a pack as read:\ngot  %v\nwant %v", got3, wantPack)
	}

	// instantiable: true is optional and is written only where it reads true.
	inst := read("instantiable", manifestText("aiops/instantiable", "instantiable: true", "registers: [{key: echoers, major: 0}]",
		`requires: {pluginApi: "0.1", definitions: {echoers: ["0.2"]}}`))
	var got4 map[string]any
	if err := json.Unmarshal(inst.Summary().Manifest, &got4); err != nil || got4["instantiable"] != true {
		t.Errorf("an instantiable manifest as read = %s; want instantiable true", inst.Summary().Manifest)
	}
}

// A start reads the manifest of each plugin of the distribution, a hundred and more, so a word of
// one is held to an expression that is there and not to one compiled for it.
func TestAWordIsReadWithoutACompile(t *testing.T) {
	for name, read := range map[string]func(){
		"okMajorMinor": func() { okMajorMinor("12.3") },
		"okSemver":     func() { okSemver("1.2.3-rc.1+build.5") },
		"okManifestID": func() { okManifestID("aiops/notifier-webhook") },
		"DurableName":  func() { _, _ = DurableName("acme/echoer") },
		"durableIdent": func() { durableIdent("some_name") },
		"durableName":  func() { durableName("some-name") },
	} {
		if n := testing.AllocsPerRun(10, read); n > 20 {
			t.Errorf("%s allocates %.0f times for one word", name, n)
		}
	}
}
