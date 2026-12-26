// SPDX-License-Identifier: Apache-2.0

// Package unitfile writes the syntax of the unit files of systemd: a section, and the
// command line of a setting. The renderer of the unit of a remote plugin uses it
// (plugins/operations/internal/unit; ADR-048 decision 41).
package unitfile

import (
	"bytes"
	"fmt"
	"strings"
)

// Section writes one section: its name and its settings in order. Every value is one
// line: a setting value is written whole, and a command line is the result of Line.
func Section(name string, settings [][2]string) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "[%s]\n", name)
	for _, kv := range settings {
		fmt.Fprintf(&b, "%s=%s\n", kv[0], kv[1])
	}
	return b.Bytes()
}

// Line writes a command line of systemd (systemd.service(5), "Command lines";
// systemd.syntax(7), "Quoting"): each word as it stands where it holds only letters,
// digits and _ . / - : = @ , +, and otherwise in double quotes, in which \ and " are
// escaped with \ and a control character as \xNN; in every word $ is written $$ and %
// is written %%, so no variable and no specifier is substituted (ADR-048 decision 41).
// The first word is a bare program, which systemd finds by its search path.
func Line(words ...string) string {
	out := make([]string, len(words))
	for i, w := range words {
		w = strings.NewReplacer("$", "$$", "%", "%%").Replace(w)
		plain := w != "" && strings.IndexFunc(w, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_./-:=@,+", r))
		}) < 0
		if plain {
			out[i] = w
			continue
		}
		var q strings.Builder
		q.WriteByte('"')
		for _, c := range []byte(w) {
			switch {
			case c == '\\' || c == '"':
				q.WriteByte('\\')
				q.WriteByte(c)
			case c < 0x20 || c == 0x7f:
				fmt.Fprintf(&q, `\x%02x`, c)
			default:
				q.WriteByte(c)
			}
		}
		q.WriteByte('"')
		out[i] = q.String()
	}
	return strings.Join(out, " ")
}
