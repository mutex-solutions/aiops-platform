// SPDX-License-Identifier: Apache-2.0

package dist

import (
	"io/fs"
	"os"
	"path"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/boot"
)

// described wants a title and a description on each field with the mark, in every subschema.
func described(t *testing.T, name string, schema any) {
	s, _ := schema.(map[string]any)
	if s["x-aiops-secret"] == true && (s["title"] == nil || s["description"] == nil) {
		t.Errorf("%s: a marked field has no title or description: %v", name, s)
	}
	for _, sub := range s {
		described(t, name, sub)
	}
}

// Each field of a first-party plugin that is named like a credential has the mark of one (ADR-073 decision 14).
func TestFirstPartySchemasMarkCredentials(t *testing.T) {
	// Match individual fields so a new lookalike still has to be reviewed.
	exceptions := map[string]string{
		"aiops/annotator/auth/secret":                                 "Name used to look up the credential per tenant.",
		"aiops/change-hub/tokenTTL":                                   "Lifetime of a grant, not the grant value.",
		"aiops/content/sources/*/auth/secret":                         "Name used to look up the credential per tenant.",
		"aiops/identity-link-slack/signIn/token":                      "Chooses the type of token returned by the issuer.",
		"aiops/llm-gateway/models/*/contextTokens":                    "Limit on length, not an authentication token.",
		"aiops/llm-gateway/models/*/outputTokens":                     "Limit on length, not an authentication token.",
		"aiops/llm-provider-openai-compatible/keySecret":              "Name used to look up the credential per tenant.",
		"aiops/logs-query-http/auth/secret":                           "Name used to look up the credential per tenant.",
		"aiops/metrics-query-http/auth/secret":                        "Name used to look up the credential per tenant.",
		"aiops/plugin-manager/registries/*/credentials":               "Path of a file in the server, not its content.",
		"aiops/remediation-executor-kubernetes/clusters/*/credential": "Name used to look up a read-only account's token.",
		"aiops/tenant-directory/limits/runBudgets/*/inputTokens":      "Run budget, not an authentication token.",
		"aiops/tenant-directory/limits/runBudgets/*/outputTokens":     "Run budget, not an authentication token.",
		"aiops/tool-mcp/auth/secret":                                  "Name used to look up the credential per tenant.",
		"aiops/tool-traces-query/auth/secret":                         "Name used to look up the credential per tenant.",
		"aiops/web/token":                                             "Chooses the type of token returned by the issuer.",
	}
	files := os.DirFS("..")
	for _, root := range []string{"loader", "plugins", "contrib", "examples", "templates", "test", "python/tests/plugins"} {
		err := fs.WalkDir(files, root, func(name string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || path.Base(name) != "plugin.yaml" {
				return err
			}
			src, err := fs.ReadFile(files, name)
			if err != nil {
				return err
			}
			var m struct {
				ID     string         `yaml:"id"`
				Schema map[string]any `yaml:"configSchema"`
			}
			if err := yaml.Unmarshal(src, &m); err != nil {
				return err
			}
			for _, field := range boot.UnmarkedSecretFields(m.Schema) {
				key := m.ID + field
				if exceptions[key] == "" {
					t.Errorf("%s: %s is not marked x-aiops-secret", name, field)
				} else {
					delete(exceptions, key)
				}
			}
			described(t, name, m.Schema)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for field, why := range exceptions {
		t.Errorf("obsolete exception %s: %s", field, why)
	}
}
