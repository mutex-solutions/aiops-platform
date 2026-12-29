// SPDX-License-Identifier: Apache-2.0

// Package shape makes the body of a request of notifier-webhook in the form that a chat service takes: a preset
// for the incoming webhooks of Discord and of Microsoft Teams, or a template of the operator for any other one
// (ADR-066, the addition of 2026-12-29).
//
// What an alert or a model wrote is text of a stranger. In a preset it calls nobody and carries no markup, control
// characters and those that turn the direction of a text are left out, and each text ends where the service would
// refuse it.
package shape

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"

	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
)

// The presets.
const (
	Discord = "discord"
	Teams   = "teams"
)

// The bounds of a text, in units of UTF-16, of which a service counts no more than these. Discord takes 2,000 in
// content, 4,096 in the description of an embed and 6,000 in an embed, with 1,024 in a field. Teams takes some
// 28 KB in a message.
const (
	maxTitle    = 250
	maxName     = 50 // of a field
	maxValue    = 200
	maxFields   = 6
	maxDiscord  = 4000
	maxCard     = 25 << 10 // bytes
	maxBody     = 3000     // of a template: services refuse a message from some 4,000 on
	maxTemplate = 16 << 10 // bytes
	maxPlaces   = 32
	cutMark     = " [cut]"
)

//kernelcheck:allow-var compiled patterns, which nothing writes
var (
	place = regexp.MustCompile(`\{\{ *([A-Za-z]+) *\}\}`)
	// mark is what Discord reads as markup. A web address stays whole, or it would lead elsewhere.
	mark = regexp.MustCompile("https?://[A-Za-z0-9._~:/?#@!$&'+,;=%-]+" + `|[\\*_~|<>#\[\]` + "`]")
)

// Check refuses a preset that there is not, and a template that is not JSON with known places inside its strings.
// No error holds the template, which may have a key of the service in it.
func Check(preset, template string) error {
	switch {
	case preset != "" && template != "":
		return errors.New("preset and template are two forms of one body: set one")
	case preset != "" && preset != Discord && preset != Teams:
		return errors.New("preset must be discord or teams")
	case len(template) > maxTemplate:
		return fmt.Errorf("template must have %d bytes at most", maxTemplate)
	case template == "":
		return nil
	}
	known, found := values(notifiers.Notification{}, "", ""), place.FindAllStringSubmatch(template, -1)
	if len(found) > maxPlaces || strings.Contains(place.ReplaceAllString(template, ""), "{{") ||
		slices.ContainsFunc(found, func(m []string) bool { _, ok := known[m[1]]; return !ok }) {
		return fmt.Errorf("template has %d places at most, each {{name}} where the name is one of %s", maxPlaces, strings.Join(slices.Sorted(maps.Keys(known)), ", "))
	}
	if !json.Valid([]byte(place.ReplaceAllString(template, "x"))) { // which is JSON inside a string alone
		return errors.New("template must be JSON, with each {{name}} inside a string")
	}
	return nil
}

// Passes reports whether the receiver of the body learns the address of a page, and so can pass it on. A channel
// of a chat cannot.
func Passes(preset, template string) bool {
	return preset == "" && (template == "" || slices.ContainsFunc(place.FindAllStringSubmatch(template, -1), func(m []string) bool { return m[1] == "recipient" }))
}

// Body returns the body for n by a preset or a template that Check takes.
func Body(preset, template string, n notifiers.Notification, id, sentAt string) ([]byte, error) {
	switch preset {
	case Discord:
		return encode(discord(n))
	case Teams:
		for most := maxCard; ; most /= 2 { // the bytes of a text say nothing of those that JSON needs for it
			if b, err := encode(teams(n, most)); err != nil || len(b) <= maxCard {
				return b, err
			}
		}
	}
	with := values(n, id, sentAt)
	// One pass: a place that a stranger wrote into a text stays as it is.
	return []byte(place.ReplaceAllStringFunc(template, func(m string) string {
		b, _ := json.Marshal(with[place.FindStringSubmatch(m)[1]]) // a string has no error
		return string(b[1 : len(b)-1])
	})), nil
}

func encode(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	err := e.Encode(v)
	return bytes.TrimSpace(b.Bytes()), err
}

// values are the places of a template. Nobody knows the markup of the service, and most call people by an @ or
// inside of <>, so a space of no width behind each of the two takes that from the text of a stranger.
func values(n notifiers.Notification, id, sentAt string) map[string]string {
	still := strings.NewReplacer("@", "@\u200b", "<", "<\u200b")
	text := func(s string, most int) string { return cut(still.Replace(s), most) }
	fields := lines(n.Fields, func(s string) string { return s })
	v := map[string]string{"id": id, "sentAt": sentAt, "class": string(n.Class), "kind": text(n.Kind, maxTitle), "pillar": text(n.Pillar, maxTitle),
		"incidentKey": text(n.IncidentKey, maxTitle), "severity": text(n.Severity, maxTitle), "title": text(oneLine(n.Title), maxTitle), "body": text(n.Body, maxBody),
		"fields": still.Replace(strings.Join(fields, "\n")), "recipient": ""}
	if n.Recipient != nil {
		v["recipient"] = n.Recipient.Address
	}
	return v
}

// lines are the fields that say something, each as one line.
func lines(fields []notifiers.Field, text func(string) string) (out []string) {
	for _, f := range fields {
		if value := oneLine(f.Value); value != "" && len(out) < maxFields {
			out = append(out, text(cut(f.Name, maxName))+": "+text(cut(value, maxValue)))
		}
	}
	return out
}

// discord is the body for an incoming webhook of Discord. allowed_mentions with nothing in it has no text call
// anybody, whatever it says.
func discord(n notifiers.Notification) any {
	plain := func(s string) string {
		return mark.ReplaceAllStringFunc(s, func(m string) string {
			if len(m) > 1 {
				return m
			}
			return `\` + m
		})
	}
	out := map[string]any{"content": "**" + plain(cut(oneLine(n.Title), maxTitle)) + "**", "allowed_mentions": map[string]any{"parse": []string{}}}
	says := strings.Join(lines(n.Fields, plain), "\n")
	// The marks of plain count too, so the text is cut until all of it fits.
	for most := maxDiscord; ; most -= 100 {
		if body := strings.TrimSpace(plain(cut(n.Body, most)) + "\n\n" + says); units(body) <= maxDiscord || most <= 100 {
			if body != "" {
				out["embeds"] = []any{map[string]any{"description": body}}
			}
			return out
		}
	}
}

// teams is the body for a workflow of Teams that posts what a webhook gets: a message with one adaptive card. A
// TextRun has no markup, where a TextBlock would make links of a text.
func teams(n notifiers.Notification, most int) any {
	line := func(text string, more map[string]any) any {
		run := map[string]any{"type": "TextRun", "text": text}
		for k, v := range more {
			run[k] = v
		}
		return map[string]any{"type": "RichTextBlock", "inlines": []any{run}}
	}
	card := []any{line(cut(oneLine(n.Title), maxTitle), map[string]any{"weight": "Bolder", "size": "Medium"})}
	for _, l := range append(strings.Split(cut(n.Body, most), "\n"), lines(n.Fields, func(s string) string { return s })...) {
		if strings.TrimSpace(l) != "" {
			card = append(card, line(l, nil))
		}
	}
	return map[string]any{"type": "message", "attachments": []any{map[string]any{"contentType": "application/vnd.microsoft.card.adaptive",
		"content": map[string]any{"$schema": "http://adaptivecards.io/schemas/adaptive-card.json", "type": "AdaptiveCard", "version": "1.4", "body": card}}}}
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func units(s string) (n int) {
	for _, r := range s {
		n += max(1, utf16.RuneLen(r))
	}
	return n
}

// cut returns s with no control character but the end of a line and the tab, none that turns the direction of the
// text around it, and most units at the most, of which the mark of a cut is a part.
func cut(s string, most int) string {
	s = strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, s)
	if units(s) <= most {
		return s
	}
	left := max(0, most-units(cutMark))
	for i, r := range s {
		if left -= max(1, utf16.RuneLen(r)); left < 0 {
			return s[:i] + cutMark
		}
	}
	return s
}
