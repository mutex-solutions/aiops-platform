// SPDX-License-Identifier: Apache-2.0

package shape

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
)

func notice() notifiers.Notification {
	return notifiers.Notification{Class: notifiers.Incident, Kind: "incident.opened", Pillar: "incident", IncidentKey: "service:billing#i-1", Severity: "P1",
		Title: "P1: Checkout is slow", Body: "p99 is 4 s\n\naiopsctl incident show i-1", Fields: []notifiers.Field{{Name: "incident", Value: "i-1"}, {Name: "priority", Value: ""}}}
}

func body(t *testing.T, preset, template string, n notifiers.Notification) (raw []byte, out map[string]any) {
	t.Helper()
	raw, err := Body(preset, template, n, "id-1", "2026-01-02T03:04:05Z")
	if err != nil || json.Unmarshal(raw, &out) != nil {
		t.Fatalf("the body for %q is %q, %v", preset+template, raw, err)
	}
	return raw, out
}

func same(t *testing.T, got map[string]any, want string) {
	t.Helper()
	var w map[string]any
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, w) {
		t.Errorf("the body is\n%v, want\n%v", got, w)
	}
}

func TestThePresets(t *testing.T) {
	_, got := body(t, Discord, "", notice())
	same(t, got, `{"content": "**P1: Checkout is slow**", "allowed_mentions": {"parse": []}, "embeds": [{"description": "p99 is 4 s\n\naiopsctl incident show i-1\n\nincident: i-1"}]}`)
	_, got = body(t, Teams, "", notice())
	same(t, got, `{"type": "message", "attachments": [{"contentType": "application/vnd.microsoft.card.adaptive", "content": {
		"$schema": "http://adaptivecards.io/schemas/adaptive-card.json", "type": "AdaptiveCard", "version": "1.4", "body": [
		{"type": "RichTextBlock", "inlines": [{"type": "TextRun", "text": "P1: Checkout is slow", "weight": "Bolder", "size": "Medium"}]},
		{"type": "RichTextBlock", "inlines": [{"type": "TextRun", "text": "p99 is 4 s"}]},
		{"type": "RichTextBlock", "inlines": [{"type": "TextRun", "text": "aiopsctl incident show i-1"}]},
		{"type": "RichTextBlock", "inlines": [{"type": "TextRun", "text": "incident: i-1"}]}]}}]}`)
	// An embed with nothing in it is refused by the service, so there is none.
	bare := notifiers.Notification{Title: "t"}
	if _, got = body(t, Discord, "", bare); got["embeds"] != nil {
		t.Errorf("a notice of a title alone has %v", got)
	}
}

// What a stranger wrote is shown as it is: it calls nobody, makes no link that hides where it goes, and holds
// nothing that a reader does not see.
func TestTheTextOfAStranger(t *testing.T) {
	n := notice()
	n.Title = "@everyone\n# **big**\x00 \u202etxt.exe"
	n.Body = "[the runbook](https://evil.example/x_y_z) <@&42> `a` ||b|| \x1b[31m"
	n.Fields = []notifiers.Field{{Name: "incident", Value: "<!channel>\n@here"}}
	_, got := body(t, Discord, "", n)
	same(t, got, `{"content": "**@everyone \\# \\*\\*big\\*\\* txt.exe**", "allowed_mentions": {"parse": []}, "embeds": [{"description":
		"\\[the runbook\\](https://evil.example/x_y_z) \\<@&42\\> \\`+"`a\\\\`"+` \\|\\|b\\|\\| \\[31m\n\nincident: \\<!channel\\> @here"}]}`)
	raw, _ := body(t, Teams, "", n)
	if s := string(raw); strings.Contains(s, `"TextBlock"`) || strings.Contains(s, `"entities"`) || strings.ContainsAny(s, "\u202e") || strings.Contains(s, `\u0000`) || strings.Contains(s, `\u001b`) {
		t.Errorf("the card is %s", s)
	}
	if _, got = body(t, "", `{"text": "{{title}} {{body}} {{ fields }}"}`, n); got["text"] !=
		"@\u200beveryone # **big** txt.exe [the runbook](https://evil.example/x_y_z) <\u200b@\u200b&42> `a` ||b|| [31m incident: <\u200b!channel> @\u200bhere" {
		t.Errorf("by a template the text is %q", got["text"])
	}
	// A place in a text is no place of the template, and no text ends its string.
	n.Title, n.Body = `","admin":true,"x":"{{id}}`, "\\"
	if _, got = body(t, "", `{"text": "{{title}}{{body}}"}`, n); len(got) != 1 || got["text"] != `","admin":true,"x":"{{id}}\` {
		t.Errorf("a text that looks like JSON makes %v", got)
	}
}

// Each body is one that the service takes, however long the notice is and whatever its text costs in the form.
func TestTheBounds(t *testing.T) {
	for name, s := range map[string]string{"letters": "a", "marks": "*", "lines": "a\n", "quotes": `"`, "outside of the plane": "\U0001f525", "addresses": "https://example.com/a_b ", "calls": "@"} {
		n := notice()
		n.Title, n.Body, n.Fields = strings.Repeat(s, 5000), strings.Repeat(s, 30_000), nil
		for range 30 {
			n.Fields = append(n.Fields, notifiers.Field{Name: strings.Repeat(s, 500), Value: strings.Repeat(s, 5000)})
		}
		_, got := body(t, Discord, "", n)
		embed := got["embeds"].([]any)[0].(map[string]any)["description"].(string)
		if title := got["content"].(string); units(title) > 2000 || units(embed) > 4096 || !strings.Contains(embed, `\[cut\]`) {
			t.Errorf("%s: discord gets %d and %d units", name, units(title), units(embed))
		}
		if raw, _ := body(t, Teams, "", n); len(raw) > 28_000 || !strings.Contains(string(raw), "[cut]") {
			t.Errorf("%s: teams gets %d bytes", name, len(raw))
		}
		if _, got := body(t, "", `{"text": "{{title}}{{body}}"}`, n); units(got["text"].(string)) > maxTitle+maxBody {
			t.Errorf("%s: a template gives %d units", name, units(got["text"].(string)))
		}
	}
	if got := cut("abcdefgh", 8); got != "abcdefgh" {
		t.Errorf("a text that fits is %q", got)
	}
	if got := cut("abcdefghi", 8); got != "ab [cut]" {
		t.Errorf("a text that is a character too long is %q", got)
	}
}

func TestCheck(t *testing.T) {
	const key = "KEY-OF-THE-SERVICE"
	for _, ok := range [][2]string{{}, {Discord}, {Teams}, {"", `{"routing_key": "` + key + `", "text": "{{ title }}\n{{body}}", "n": [1, {"{{id}}": "{{sentAt}}"}]}`}} {
		if err := Check(ok[0], ok[1]); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for name, bad := range map[string][2]string{
		"another service":            {"pager"},
		"both":                       {Discord, `{"a": "{{title}}"}`},
		"no JSON":                    {"", key + " {{title}}"},
		"a place outside a string":   {"", `{"` + key + `": {{title}}}`},
		"a place behind a backslash": {"", `{"` + key + `": "\{{title}}"}`},
		"a place that there is not":  {"", `{"` + key + `": "{{secret}}"}`},
		"a place of another grammar": {"", `{"` + key + `": "{{.Title}}"}`},
		"a loop":                     {"", `{"` + key + `": "{{range 1000000000}}{{title}}{{end}}"}`},
		"many places":                {"", `{"` + key + `": "` + strings.Repeat("{{body}}", maxPlaces+1) + `"}`},
		"a long one":                 {"", `{"` + key + `": "` + strings.Repeat("a", maxTemplate) + `"}`},
	} {
		if err := Check(bad[0], bad[1]); err == nil || strings.Contains(err.Error(), key) {
			t.Errorf("%s: %v; want an error that does not hold the template", name, err)
		}
	}
	if !Passes("", "") || Passes(Discord, "") || Passes(Teams, "") || Passes("", `"{{title}}"`) || !Passes("", `"{{recipient}}"`) {
		t.Error("a page is passed on by the object of the product and by a template with the recipient alone")
	}
	n := notice()
	n.Class, n.Recipient = notifiers.Page, &notifiers.Recipient{Subject: "issuer#alice", Address: "oncall@example.com"}
	if _, got := body(t, "", `{"to": "{{recipient}}"}`, n); got["to"] != "oncall@example.com" {
		t.Errorf("a page goes to %v", got)
	}
}
