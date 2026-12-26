// SPDX-License-Identifier: Apache-2.0

// Package relay writes a notification as a mail and hands it to a mail relay over SMTP (RFC 5321).
// It dials nothing by itself.
package relay

import (
	"bytes"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"time"

	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
)

// maxSubject is the length of a subject, in characters. The title is whole in the text.
const maxSubject = 200

// Compose writes n as a mail of plain text. It refuses a header value that holds a line end, which
// would begin a header, or a text, that somebody else wrote. A title may hold one, since a label
// of an alert may, and an alert that nobody hears of is worse than a subject on one line.
func Compose(n notifiers.Notification, from *mail.Address, to []string, id string, now time.Time) ([]byte, error) {
	list := make([]string, len(to))
	for i, a := range to {
		if !IsAddress(a) { // String would drop the line end
			return nil, fmt.Errorf("%w: one for the header To is no mail address", notifiers.ErrAddress)
		}
		list[i] = (&mail.Address{Address: a}).String()
	}
	var b bytes.Buffer
	for _, h := range [][2]string{
		{"From", from.String()},
		{"To", strings.Join(list, ", ")},
		{"Subject", subject(n.Title)},
		{"Date", now.Format(time.RFC1123Z)},
		{"Message-ID", "<" + id + ">"},
		{"Auto-Submitted", "auto-generated"}, // RFC 3834: nobody's absence note answers it
		{"MIME-Version", "1.0"},
		{"Content-Type", "text/plain; charset=utf-8"},
		{"Content-Transfer-Encoding", "quoted-printable"},
	} {
		if strings.ContainsAny(h[1], "\r\n") {
			return nil, fmt.Errorf("the value of the header %s holds a line end", h[0])
		}
		switch h[0] { // a line has 998 bytes at most
		case "To":
			h[1] = strings.ReplaceAll(h[1], ", ", ",\r\n ")
		case "Subject":
			h[1] = strings.ReplaceAll(h[1], "?= =?", "?=\r\n =?")
		}
		b.WriteString(h[0] + ": " + h[1] + "\r\n")
	}
	b.WriteString("\r\n")
	w := quotedprintable.NewWriter(&b)
	_, _ = w.Write([]byte(text(n))) // neither fails on a buffer
	_ = w.Close()
	return b.Bytes(), nil
}

// IsAddress holds for a mail address that stands alone, with no name, no line end and no other
// control character.
func IsAddress(s string) bool {
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && !strings.ContainsFunc(s, control)
}

func control(r rune) bool { return r < ' ' || r == 0x7f }

// subject is title on one line, in encoded words where it needs them.
func subject(title string) string {
	line := []rune(strings.Join(strings.FieldsFunc(strings.ToValidUTF8(title, "?"), func(r rune) bool { return r == ' ' || control(r) }), " "))
	if len(line) > maxSubject {
		line = append(line[:maxSubject-1], '…')
	}
	return mime.QEncoding.Encode("utf-8", string(line))
}

// text is all that a reader sees of n below the subject.
func text(n notifiers.Notification) string {
	var b strings.Builder
	b.WriteString(n.Title + "\n\n")
	if n.Body != "" {
		b.WriteString(n.Body + "\n\n")
	}
	line := func(name, value string) {
		if value != "" {
			b.WriteString(name + ": " + value + "\n")
		}
	}
	for _, f := range n.Fields {
		line(f.Name, f.Value)
	}
	line("Incident", n.IncidentKey)
	line("Severity", n.Severity)
	line("Pillar", n.Pillar)
	return b.String()
}
