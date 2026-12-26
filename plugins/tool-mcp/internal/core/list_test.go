// SPDX-License-Identifier: Apache-2.0

package core

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
)

func decoded(t testing.TB, s string) (list []*mcp.Tool) {
	if err := json.Unmarshal([]byte(s), &list); err != nil {
		t.Fatal(err)
	}
	return list
}

// The text that a digest is over is written down here, so that a publisher can make it with any tool.
func TestTheTextOfADigest(t *testing.T) {
	list := decoded(t, `[{"name":"b","inputSchema":{"type":"object","properties":{"z":{"enum":[1.5,2]},"a":{}}},"icons":[{"src":"x"}],"_meta":{"v":1}},
		{"name":"a","description":"<a> & b","title":"A","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}}]`)
	const a = `{"annotations":{"destructiveHint":true,"idempotentHint":false,"openWorldHint":true,"readOnlyHint":true},"description":"<a> & b","inputSchema":{"type":"object"},"name":"a","title":"A"}`
	const b = `{"inputSchema":{"properties":{"a":{},"z":{"enum":[1.5,2]}},"type":"object"},"name":"b"}`
	whole, each := Digests(list)
	if whole != digest([]byte("["+a+","+b+"]")) || each["a"] != digest([]byte(a)) || each["b"] != digest([]byte(b)) {
		t.Errorf("the texts are %s and %s", canonical(fields(list[1])), canonical(fields(list[0])))
	}
	if empty, _ := Digests(nil); empty != digest([]byte("[]")) {
		t.Error("an empty list has another text than []")
	}
}

// The parameters of a server become ones that the registry takes, and no rule is lost unsaid.
func TestTheParametersOfAServer(t *testing.T) {
	for _, c := range []struct{ in, out string }{
		{`{"type":"object"}`, `{"type":"object"}`},
		{`{"properties":{"a":true}}`, `{"properties":{"a":{}},"type":"object"}`},
		{`{"type":"object","properties":{"at":{"type":"string","format":"date-time","description":"When."}}}`,
			`{"properties":{"at":{"description":"When. The server also holds it to {\"format\":\"date-time\"}","type":"string"}},"type":"object"}`},
		{`{"type":"object","properties":{"n":{"anyOf":[{"type":"integer","minimum":1},{"type":"null"}],"default":null,"title":"N"}}}`,
			`{"properties":{"n":{"default":null,"minimum":1,"title":"N","type":"integer"}},"type":"object"}`},
		{`{"type":"object","properties":{"n":{"type":["string","null"]},"m":{"type":["string","integer"]},"k":{"const":"x"}}}`,
			`{"properties":{"k":{"enum":["x"]},"m":{"description":"The server also holds it to {\"type\":[\"string\",\"integer\"]}"},"n":{"type":"string"}},"type":"object"}`},
		{`{"type":"object","$defs":{"r":{"type":"object","properties":{"from":{"type":"string"}},"required":["from"]}},"properties":{"range":{"$ref":"#/$defs/r"}}}`,
			`{"properties":{"range":{"properties":{"from":{"type":"string"}},"required":["from"],"type":"object"}},"type":"object"}`},
		{`{"type":"object","properties":{"p":{"type":"string","pattern":"^(?=x)"}},"additionalProperties":false}`,
			`{"additionalProperties":false,"properties":{"p":{"description":"The server also holds it to {\"pattern\":\"^(?=x)\"}","type":"string"}},"type":"object"}`},
	} {
		var in any
		if err := json.Unmarshal([]byte(c.in), &in); err != nil {
			t.Fatal(err)
		}
		got := canonical(params(in))
		if string(got) != c.out {
			t.Errorf("%s becomes\n%s, want\n%s", c.in, got, c.out)
		}
		s := tools.ToolSpec{Name: "x", Description: "x", Params: got, Effects: tools.Read}
		if err := s.Check(); err != nil {
			t.Error(err)
		}
	}
	// A schema that refers to itself ends, and one that refers to nothing says so.
	for _, in := range []string{`{"type":"object","properties":{"next":{"$ref":"#"}}}`, `{"type":"object","properties":{"next":{"$ref":"#/$defs/none"}}}`, `{"$ref":"#"}`} {
		var v any
		_ = json.Unmarshal([]byte(in), &v)
		s := tools.ToolSpec{Name: "x", Description: "x", Params: canonical(params(v)), Effects: tools.Read}
		if err := s.Check(); err != nil {
			t.Errorf("%s: %v", in, err)
		}
	}
}

// A schema that refers to itself in several places does not grow with each step down.
func TestASchemaThatRefersToItselfStaysSmall(t *testing.T) {
	var v any
	if err := json.Unmarshal([]byte(`{"type":"object","properties":{"filter":{"$ref":"#/$defs/f"}},"$defs":{"f":{"type":"object","description":"A filter.","properties":{
		"and":{"type":"array","items":{"$ref":"#/$defs/f"}},"or":{"type":"array","items":{"$ref":"#/$defs/f"}},"not":{"$ref":"#/$defs/f"},"field":{"type":"string"}}}}}`), &v); err != nil {
		t.Fatal(err)
	}
	got := canonical(params(v))
	if len(got) > 2000 || !strings.Contains(string(got), "as the one around it that it refers to") {
		t.Errorf("the parameters have %d bytes: %.600s", len(got), got)
	}
	// One whose parts each refer to the next one several times is cut off, and its size then refuses it.
	defs := map[string]any{}
	for i := range 8 {
		props := map[string]any{}
		for j := range 4 {
			props[string(rune('a'+j))] = map[string]any{"$ref": "#/$defs/" + string(rune('a'+i+1))}
		}
		defs[string(rune('a'+i))] = map[string]any{"properties": props}
	}
	defs["i"] = map[string]any{"type": "string"}
	begun := time.Now()
	if got := canonical(params(map[string]any{"$ref": "#/$defs/a", "$defs": defs})); len(got) <= maxParams || len(got) > 20*maxParams || time.Since(begun) > 5*time.Second {
		t.Errorf("the parameters have %d bytes after %s", len(got), time.Since(begun))
	}
	if _, err := new(row).spec(&mcp.Tool{Name: "big", Description: "x", InputSchema: map[string]any{"$ref": "#/$defs/a", "$defs": defs}}); err == nil || !strings.Contains(err.Error(), `"big"`) || !strings.Contains(err.Error(), "bytes") {
		t.Errorf("a tool with parameters past the bound = %v", err)
	}
}

func TestANameOrAnAnnotationThatSaysThatAToolWrites(t *testing.T) {
	for text, want := range map[string]bool{
		`{"name":"query"}`: false, `{"name":"field_names"}`: false, `{"name":"settings"}`: false, `{"name":"getChangelog"}`: false,
		`{"name":"delete_stream"}`: true, `{"name":"createIssue"}`: true, `{"name":"SetLevel"}`: true, `{"name":"issues.update"}`: true, `{"name":"repo/write-file"}`: true,
		`{"name":"query","annotations":{"destructiveHint":true}}`:                      true,
		`{"name":"query","annotations":{"readOnlyHint":true,"destructiveHint":true}}`:  false,
		`{"name":"query","annotations":{"readOnlyHint":false,"idempotentHint":false}}`: false,
		// A hint that has a meaning for a tool that writes alone says that this one does.
		`{"name":"query","annotations":{"readOnlyHint":false,"destructiveHint":false}}`: true,
		`{"name":"query","annotations":{"idempotentHint":true}}`:                        true,
		// Any word of a name.
		`{"name":"issue_write"}`: true, `{"name":"repoCreateFile"}`: true, `{"name":"push_files"}`: true, `{"name":"send-message"}`: true, `{"name":"execute_sql"}`: true,
		`{"name":"silence_alert"}`: true, `{"name":"scale_deployment"}`: true, `{"name":"HTTPPost"}`: true, `{"name":"get_last_update"}`: true, `{"name":"list_posts"}`: false,
	} {
		if got := writes(decoded(t, "["+text+"]")[0]); got != "" != want {
			t.Errorf("%s writes: %q, want %v", text, got, want)
		}
	}
}

// A recorded list says the same as that of the server which a row reads.
func TestReadARecordedList(t *testing.T) {
	r, err := Read([]byte(`[{"name":"query","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}},{"name":"delete_stream","inputSchema":{"type":"object"}}]`))
	whole, each := Digests([]*mcp.Tool{{Name: "delete_stream", InputSchema: map[string]any{"type": "object"}},
		{Name: "query", InputSchema: map[string]any{"type": "object"}, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}})
	if err != nil || r.Digest != whole || !reflect.DeepEqual(r.Each, each) || len(r.Writes) != 1 || r.Writes["delete_stream"] == "" {
		t.Errorf("Read = %+v, %v; want the digest %s", r, err, whole)
	}
	for _, bad := range []string{"", "{}", `[{"description":"nameless"}]`, "[null]"} {
		if _, err := Read([]byte(bad)); err == nil {
			t.Errorf("Read takes %q", bad)
		}
	}
}

// The operations of the servers that a pack for this product is written for: alerts, incidents, clusters.
func TestTheVerbsOfOperations(t *testing.T) {
	for _, name := range []string{"acknowledge_alert", "ackAlert", "resolve_incident", "reopen_incident", "mute_rule", "unmute_rule", "snooze_alert", "suppress_alert", "rollback_release", "revert_commit",
		"drain_node", "cordon_node", "uncordon_node", "evict_pod", "taint_node", "reboot_host", "shutdown_host", "suspend_job", "resume_job", "pause_rollout", "run_job", "rerun_job", "sync_application", "edit_dashboard",
		"save_dashboard", "submit_form", "commit_file", "grant_role", "invite_user", "add_comment", "comment_issue", "reply_thread", "notify_team", "escalate_incident", "rotate_key", "import_rules", "restore_backup", "promote_build", "terminate_session"} {
		if writes(decoded(t, `[{"name":"`+name+`"}]`)[0]) == "" {
			t.Errorf("%s is taken for a tool that reads", name)
		}
	}
	for _, name := range []string{"list_alerts", "get_runbook", "list_pages", "read_comments", "list_commits", "get_resolved_incidents", "query_range", "synced_applications"} {
		if why := writes(decoded(t, `[{"name":"`+name+`"}]`)[0]); why != "" {
			t.Errorf("%s: %s", name, why)
		}
	}
}
