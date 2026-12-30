// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

const settingsSchema = `configSchema: {$schema: "https://json-schema.org/draft/2020-12/schema", type: object, properties: {rules: {type: array, items: {type: object, properties: {apiKey: {type: string, title: "API key", x-aiops-secret: true}, botTOKEN: {type: string}}}}}}`

func TestManifestRequiresSettingsSchemaAPI(t *testing.T) {
	for _, mode := range []ManifestMode{ManifestStrict, ManifestLenient} {
		for _, annotation := range []string{`title: "Name"`, `description: "Help"`, `x-aiops-secret: true`} {
			for _, api := range []string{"0.6", "0.7"} {
				schema := fmt.Sprintf(`configSchema: {$schema: %q, properties: {rules: {additionalProperties: {type: string, %s}}}}`,
					jsonSchemaDialect, annotation)
				src := manifestText("acme/settings", schema, fmt.Sprintf(`requires: {pluginApi: %q, definitions: {}}`, api))
				_, err := ReadManifest("plugin.yaml", []byte(src), mode)
				if api == "0.6" && (err == nil || !strings.Contains(err.Error(), "requires pluginApi 0.7")) || api == "0.7" && err != nil {
					t.Errorf("%s with pluginApi %s: %v", annotation, api, err)
				}
			}
		}
	}
}

func TestPluginCheckWarnsAboutUnmarkedCredentialNames(t *testing.T) {
	b := newBox(t)
	b.extra["settings/plugin.yaml"] = &fstest.MapFile{Data: []byte(manifestText("acme/settings", settingsSchema,
		"runtimes: [remote]", "requires: {remoteProtocol: [0], definitions: {}}"))}
	q := launch.ManifestRequest{Dir: "/x/settings"}
	tb := b.start(t, nil)
	_, ds, err := tb.ReadManifest(t.Context(), q)
	if err != nil || !slices.ContainsFunc(errorTexts(ds), func(s string) bool { return strings.Contains(s, "requires pluginApi 0.7") }) {
		t.Fatalf("old release: diagnostics %v, error %v", ds, err)
	}
	d := newTestDist()
	d.pluginAPI = "0.7"
	b.extra["distribution.yaml"] = &fstest.MapFile{Data: d.text()}
	q.Against = "/x/distribution.yaml"
	_, ds, err = tb.ReadManifest(t.Context(), q)
	if err != nil || len(ds) != 1 || !ds[0].Warning || !strings.Contains(ds[0].Text, "/rules/*/botTOKEN") {
		t.Errorf("current release: diagnostics %v, error %v", ds, err)
	}
}

func TestGateRequiresSettingsSchemaAPIForRemoteCode(t *testing.T) {
	src := manifestText("acme/settings", settingsSchema, "runtimes: [remote]", "requires: {remoteProtocol: [0], definitions: {}}")
	m, err := ReadManifest("plugin.yaml", []byte(src), ManifestLenient)
	if err != nil {
		t.Fatal(err)
	}
	for _, api := range []string{"0.6", "0.7"} {
		g := gate{in: GateInput{Entry: EntryBoot, Dist: &Distribution{Serves: Serves{PluginAPI: api}}}}
		got := g.versions(ComposedRow{Row: Row{ID: "settings"}}, &subject{man: m}, "acme/settings")
		if api == "0.6" && (len(got) != 1 || got[0].Rule != RuleAuthorAPI) || api == "0.7" && len(got) != 0 {
			t.Errorf("remote configSchema with served pluginApi %s: %v", api, got)
		}
	}
}

func TestSchemaFindingsNameOnlyFields(t *testing.T) {
	src := manifestText("acme/settings", `configSchema: {$schema: "https://json-schema.org/draft/2020-12/schema", properties: {external: {additionalProperties: {properties: {apiKeyId: {type: string}, privateKey: {type: string}, TOKEN: {type: string}}}}, "tenant~/passwd": {type: string}, Passwords: {type: string}, extraDSN: {type: string}, CredentialID: {type: string}, SECRET: {type: string}}, examples: [{title: x, token: z}]}`)
	m, err := ReadManifest("plugin.yaml", []byte(src), ManifestStrict)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/CredentialID", "/Passwords", "/SECRET", "/external/*/TOKEN", "/external/*/apiKeyId", "/external/*/privateKey", "/extraDSN", "/tenant~0~1passwd"}
	if got := UnmarkedSecretFields(m.ConfigSchema); !slices.Equal(got, want) {
		t.Errorf("unmarked fields %q, want %q", got, want)
	}
}
