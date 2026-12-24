// SPDX-License-Identifier: Apache-2.0

package scrub

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// view is a text as its reader sees it, with the escapes that stand in it decoded: those of JSON
// at any depth, the colour codes of a terminal and its choice of a character set, which part words
// as a space does, and the full-width signs. from is where each byte of it begins in the text as it
// is written, and the end of that text; nil where the two are one.
type view struct {
	text string
	from []int
}

// hidden are the signs that no reader sees. They part two words, and stand inside an identifier
// too, so a text that has one is looked at with them and without.
const hidden = "\u00ad\u200b\u200c\u200d\u2060\ufeff"

const (
	escapeRE = `(?:\x1b|\\+(?:u001[bB]|x1[bB]|033|e))(?:\[[0-?]*[A-Za-z]|[()][0-9A-Z])|\\+(?:[bfnrt/]|u[0-9A-Fa-f]{4}|x[0-9A-Fa-f]{2})|[\x{ff01}-\x{ff5e}]`
	quotedRE = escapeRE + `|%(?:25)*[0-9A-Fa-f]{2}` // and those of a URL
)

// eye is what a text is read with.
type eye struct{ escapes, quoted, hidden *regexp.Regexp }

func newEye() eye {
	return eye{regexp.MustCompile(escapeRE), regexp.MustCompile(quotedRE), regexp.MustCompile(`[` + hidden + `]`)}
}

// read returns the view of v that decodes what re matches.
func (v view) read(re *regexp.Regexp) view {
	units := re.FindAllStringIndex(v.text, -1)
	if len(units) == 0 {
		return v
	}
	var b strings.Builder
	from := make([]int, 0, len(v.text)+1)
	put := func(s string, start, step int) {
		b.WriteString(s)
		for i := range len(s) {
			from = append(from, v.start(start+i*step))
		}
	}
	at := 0
	for _, u := range units {
		put(v.text[at:u[0]], at, 1)
		put(decode(v.text[u[0]:u[1]]), u[0], 0)
		at = u[1]
	}
	put(v.text[at:], at, 1)
	return view{b.String(), append(from, v.start(len(v.text)))}
}

func (v view) start(at int) int {
	if v.from == nil {
		return at
	}
	return v.from[at]
}

// decode returns what the escape unit stands for.
func decode(unit string) string {
	last := unit[len(unit)-1]
	sign := strings.TrimLeft(unit, `\`)
	switch {
	case strings.Contains(hidden, unit):
		return ""
	case strings.ContainsAny(unit, "[()"):
		return " "
	case unit[0] == '%' || sign[0] == 'x':
		n, _ := strconv.ParseUint(unit[len(unit)-2:], 16, 8)
		return string([]byte{byte(n)})
	case sign == unit: // full-width
		return string([]rune(unit)[0] - '\uff01' + '!')
	case sign[0] == 'u':
		n, _ := strconv.ParseUint(sign[1:], 16, 16)
		return string(rune(n))
	case last == '/':
		return "/"
	}
	return map[byte]string{'b': "\b", 'f': "\f", 'n': "\n", 'r': "\r", 't': "\t"}[last]
}

// views are the ways to look at a text: as it is written, with its escapes decoded, and with
// those of a URL decoded too, each without the hidden signs as well where there is one.
type views struct{ written, plain, quoted []view }

func (e eye) look(text string) (v views) {
	raw := view{text: text}
	plain, quoted := raw.read(e.escapes), raw.read(e.quoted)
	v = views{[]view{raw}, []view{plain}, []view{quoted}}
	if strings.ContainsAny(text, hidden) || strings.ContainsAny(quoted.text, hidden) {
		v.plain, v.quoted = append(v.plain, plain.read(e.hidden)), append(v.quoted, quoted.read(e.hidden))
	}
	return v
}

// unspaced are the letters that stand against a word or a number of another script with no space
// between: those of the scripts that write no spaces, and of Korean, which puts its particles
// there.
const unspaced = `\p{Han}\p{Hiragana}\p{Katakana}\p{Bopomofo}\p{Hangul}\p{Thai}\p{Lao}\p{Khmer}\p{Myanmar}\p{Tibetan}ー`

// word reports whether r can be of a word that a number beside it is a part of.
func word(r rune) bool {
	return r == '_' || unicode.IsDigit(r) || unicode.IsLetter(r) && r != 'ー' && !unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana,
		unicode.Bopomofo, unicode.Hangul, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar, unicode.Tibetan)
}
