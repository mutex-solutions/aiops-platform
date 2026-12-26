// SPDX-License-Identifier: Apache-2.0

package commandharness_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	row "github.com/mutex-solutions/aiops-platform/plugins/command-harness"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/fake"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "rewrite the help goldens")

// MountCommands mounts the row on a root of its own for the obligations of commands, as step 5 of
// plugin check does.
func MountCommands(t *testing.T) (conformance.Subject, *kernel.Root) {
	t.Cleanup(func() { _ = os.RemoveAll("harness-sidecar") }) // what harness setup writes where it is called
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("the-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := kerneltest.New(t)
	_, dialer := dialerfake.New()
	kerneltest.Mount(root, dialer)
	url, _ := site(t)
	return conformance.Contribution(root.Plugin(row.Plugin, map[string]any{"url": url, "tokenFile": token}), "fixtures"), root
}

// The row keeps the obligations of a command on the cases of its fixtures (ADR-061 decision 5).
func TestObligations(t *testing.T) { conformance.Run(t, MountCommands) }

// The help of each command is the CLI spec (ADR-061 decision 30).
func TestHelp(t *testing.T) { conformance.Help(t, MountCommands, *update) }

func dispatch(t *testing.T, argv ...string) (code int, out, errOut string) {
	t.Helper()
	root := kerneltest.New(t)
	rec, p := fake.New()
	rec.Env = map[string]string{row.TokenVariable: "the-token"}
	_, dialer := dialerfake.New()
	kerneltest.Mount(root, p, dialer, row.Plugin)
	var o, e bytes.Buffer
	code, _ = rec.Dispatch(t.Context(), argv, commands.Streams{In: strings.NewReader(""), Out: &o, Err: &e})
	return code, o.String(), e.String()
}

const key = "aiops-vk.acme.0123456789012345678901234567890123456789012"

func site(t *testing.T) (url string, asked *[]string) {
	t.Helper()
	asked = &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*asked = append(*asked, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"tenant": "acme", "instance": "harness-sidecar", "key": key,
			"models": map[string]any{"standard": map[string]int{"contextTokens": 131072, "outputTokens": 8192}}})
	}))
	t.Cleanup(srv.Close)
	return srv.URL, asked
}

// The files have the key where the process reads it, the one model, and every toolset off.
func TestTheSettingsOfTheProcess(t *testing.T) {
	url, asked := site(t)
	for _, tools := range []string{"request", "facade"} {
		dir := filepath.Join(t.TempDir(), "new", "out")
		code, out, errOut := dispatch(t, "harness", "setup", "--url", url, "--gateway-url", "https://kernel:8081", "--out", dir, "--tools", tools, "--max-steps", "9")
		if code != 0 || strings.Contains(out+errOut, key) || !strings.Contains(out, "for the tenant acme") {
			t.Fatalf("exit %d: %s%s", code, out, errOut)
		}
		read := func(name string, into any) string {
			t.Helper()
			path := filepath.Join(dir, name)
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if is, _ := os.Stat(path); is.Mode().Perm() != 0o600 {
				t.Errorf("%s has the mode %s", name, is.Mode())
			}
			if into != nil {
				// One line of comment, and then JSON, which YAML takes.
				if head, body, _ := bytes.Cut(b, []byte("\n")); !bytes.HasPrefix(head, []byte("# ")) {
					t.Errorf("%s starts with %q", name, head)
				} else if err := json.Unmarshal(body, into); err != nil {
					t.Fatal(err)
				}
			}
			return string(b)
		}
		var models map[string]struct {
			Model     string
			APIBase   string         `json:"api_base"`
			APIKey    string         `json:"api_key"`
			MaxTokens int            `json:"max_tokens"`
			Args      map[string]int `json:"custom_args"`
		}
		read("model_list.yaml", &models)
		if m := models["aiops-acme-standard"]; len(models) != 1 || m.Model != "openai/standard" || m.APIBase != "https://kernel:8081/v1/llm" || m.APIKey != key || m.MaxTokens != 8192 || m.Args["max_context_size"] != 131072 {
			t.Errorf("the models are %+v", models)
		}
		var config struct {
			MaxSteps int                                `json:"max_steps"`
			Toolsets map[string]struct{ Enabled *bool } `json:"toolsets"`
			Servers  map[string]struct {
				Config struct {
					URL     string
					Headers map[string]string
					Extra   map[string]string `json:"extra_headers"`
				}
			} `json:"mcp_servers"`
			FastModel any `json:"fast_model"`
		}
		read("config.yaml", &config)
		if config.MaxSteps != 9 || len(config.Toolsets) < 45 || config.FastModel != nil || (len(config.Servers) == 1) != (tools == "facade") {
			t.Errorf("the config is %+v", config)
		}
		for name, s := range config.Toolsets {
			if s.Enabled == nil || *s.Enabled {
				t.Errorf("the toolset %s is not off", name)
			}
		}
		if s := config.Servers["aiops-tools"].Config; tools == "facade" && (s.URL != "https://kernel:8081/v1/tools" || s.Headers["Authorization"] != "Bearer "+key || !strings.Contains(s.Extra["X-Aiops-Run"], "request_context.headers['X-Aiops-Run']")) {
			t.Errorf("the MCP server is %+v", s)
		}
		env := strings.Split(strings.TrimSpace(read("harness.env", nil)), "\n")
		for _, want := range []string{"ENABLED_PROMPTS=system_prompt_additions", "ENABLED_SCHEDULED_PROMPTS=false", "ENABLE_CONVERSATION_WORKER=false", "ROBUSTA_AI=false", "HOLMES_DISABLE_STRICT_TOOL_CALLS=true"} {
			if !slices.Contains(env, want) {
				t.Errorf("harness.env lacks %s: %q", want, env)
			}
		}
	}
	if want := "PUT /v1/admin/harness-keys/harness-sidecar Bearer the-token"; !slices.Equal(*asked, []string{want, want}) {
		t.Errorf("the site was asked %q", *asked)
	}
}

func TestRevoke(t *testing.T) {
	url, asked := site(t)
	if code, out, errOut := dispatch(t, "harness", "revoke", "--url", url); code != 0 || !strings.Contains(out, "is deleted") || !slices.Equal(*asked, []string{"DELETE /v1/admin/harness-keys/harness-sidecar Bearer the-token"}) {
		t.Errorf("exit %d: %s%s, and the site was asked %q", code, out, errOut, *asked)
	}
}
