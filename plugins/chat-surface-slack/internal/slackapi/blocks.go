// SPDX-License-Identifier: Apache-2.0

package slackapi

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/slack-go/slack"
	"github.com/slack-go/slack/slackutilsx"
)

// Message is what a reader sees.
type Message struct {
	As    string // the name that it is posted under, "" for that of the app
	Title string
	Text  string
	Lines []Line
	Steps []Step
	Aside bool // it is a finding on the way to an answer, and shown as a task that is done
}

// Line is a named value below the text.
type Line struct{ Name, Value string }

// Step is a button.
type Step struct {
	Verb, Ref, Label string
	URL              string // opened in the browser, in place of a click
	Confirm          bool
	Form             []Input
	Only             []string // the users who see it, none for everybody
}

// The bounds of Slack on one text of a block, on the blocks of a message and on its plain form.
const (
	maxBlock  = 2900
	maxBlocks = 45
	maxPlain  = 3000
	maxDetail = 8000 // characters of a finding, whose block Slack gives no bound
	maxTask   = 150
	maxSteps  = 25
	maxValue  = 2000
)

// options are the text and the blocks of m. What a person or a model wrote starts no mention: every text is
// escaped.
func (m *Message) options() []slack.MsgOption {
	if m == nil {
		return nil
	}
	body := m.Text
	for _, l := range m.Lines {
		body += "\n" + l.Name + ": " + l.Value
	}
	whole := strings.TrimSpace(m.Title + "\n" + body)
	var blocks []slack.Block
	if m.Title != "" {
		for _, p := range Pieces(m.Title, maxBlock) {
			blocks = append(blocks, slack.NewSectionBlock(mrkdwn("*"+strings.ReplaceAll(slackutilsx.EscapeMessage(p), "\n", " ")+"*"), nil, nil))
		}
	}
	if m.Aside {
		blocks = []slack.Block{finding(m.Title, strings.TrimSpace(body))}
	} else {
		for _, p := range Pieces(strings.TrimSpace(body), maxBlock) {
			blocks = append(blocks, slack.NewSectionBlock(mrkdwn(slackutilsx.EscapeMessage(p)), nil, nil))
		}
	}
	if len(blocks) > maxBlocks {
		blocks = append(blocks[:maxBlocks], slack.NewSectionBlock(mrkdwn("_The rest is cut: Slack takes no more in one message._"), nil, nil))
	}
	if len(m.Steps) > 0 {
		var row []slack.BlockElement
		for i, s := range m.Steps[:min(len(m.Steps), maxSteps)] {
			row = append(row, s.button(i))
		}
		blocks = append(blocks, slack.NewActionBlock("", row...))
	}
	out := []slack.MsgOption{slack.MsgOptionText(cut(whole, maxPlain), true), slack.MsgOptionBlocks(blocks...), slack.MsgOptionDisableLinkUnfurl(), slack.MsgOptionDisableMediaUnfurl()}
	if m.As != "" {
		out = append(out, slack.MsgOptionUsername(m.As))
	}
	return out
}

// finding is the card of a task that is done, which is what Slack shows for a task_update of a stream. It
// has a message of its own, since the answer alone is a stream. Its text is rich text, in which Slack reads
// neither a mention nor a link.
func finding(title, body string) slack.Block {
	first, _, _ := strings.Cut(body, "\n")
	details := slack.NewRichTextSection(slack.NewRichTextSectionTextElement(cut(body, maxDetail), nil))
	return slack.NewTaskCardBlock("finding", cut(cmp.Or(title, first), maxTask)).WithStatus(slack.TaskCardStatusComplete).WithDetails(slack.NewRichTextBlock("", details))
}

// The ids of the buttons: the verb, then the place, since Slack wants no id twice in a message. A click on
// one that opens an address comes back too, and is nothing.
const opens, asks, sep = "open", "ask", "#"

// Asked is the value of a button with a form, which the click brings back: so the receiver can show the form
// at once.
type Asked struct {
	Ref   string  `json:"r"`
	Label string  `json:"t"`
	Form  []Input `json:"f"`
}

func (s Step) button(i int) *slack.ButtonBlockElement {
	b := slack.NewButtonBlockElement(fmt.Sprint(s.Verb, sep, i), s.Ref, plain(cut(s.Label, 75)))
	b.VisibleToUserIDs = s.Only
	if s.URL != "" {
		b.ActionID, b.URL, b.Value = fmt.Sprint(opens, sep, i, sep), s.URL, ""
		return b
	}
	if len(s.Form) > 0 {
		if raw, err := json.Marshal(Asked{s.Ref, s.Label, s.Form}); err == nil && len(raw) <= maxValue {
			b.ActionID, b.Value = fmt.Sprint(s.Verb, sep, i, sep, asks), string(raw)
		}
	}
	if s.Confirm {
		b.Style = slack.StylePrimary
		b.Confirm = slack.NewConfirmationBlockObject(plain("Are you sure?"), plain(cut(s.Label, 200)+": this goes out under your name."), plain(cut(s.Label, 30)), plain("Cancel"))
	}
	return b
}

func plain(s string) *slack.TextBlockObject {
	return slack.NewTextBlockObject(slack.PlainTextType, s, false, false)
}

// mrkdwn is a text that is escaped already, in which Slack makes no link and no mention of its own.
func mrkdwn(s string) *slack.TextBlockObject {
	return slack.NewTextBlockObject(slack.MarkdownType, s, false, true)
}

// calm is a text for a message that grows, which takes Markdown and no escaped text: a zero width space
// takes the meaning from what Slack reads as a mention.
func calm(s string) string {
	return strings.NewReplacer("<!", "<\u200b!", "<@", "<\u200b@", "<#", "<\u200b#").Replace(s)
}

// cut is s with n characters at the most.
func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-3]) + "..."
	}
	return s
}

// Pieces are the parts of s of n characters at the most, cut at the end of a line or at a space where there
// is one in the second half. An empty text has none.
func Pieces(s string, n int) (out []string) {
	for r := []rune(s); len(r) > 0; {
		at := min(n, len(r))
		if at < len(r) {
			head := string(r[:at])
			for _, end := range []string{"\n", " "} {
				if i := strings.LastIndex(head, end); i > len(head)/2 {
					at = len([]rune(head[:i])) + 1
					break
				}
			}
		}
		out = append(out, string(r[:at]))
		r = r[at:]
	}
	return out
}

// Clicked reads the id and the value of a button that a person clicked. form is what to ask the person first,
// nil for nothing, and opened says that the button only opened an address.
func Clicked(id, value string) (verb string, form *Asked, opened bool, err error) {
	verb, rest, _ := strings.Cut(id, sep)
	switch _, kind, more := strings.Cut(rest, sep); {
	case more && kind == asks:
		form = &Asked{}
		if err := json.Unmarshal([]byte(value), form); err != nil || form.Ref == "" || len(form.Form) == 0 {
			return "", nil, false, errors.New("slack: the button has no form")
		}
	case more:
		return "", nil, true, nil
	}
	return verb, form, false, nil
}
