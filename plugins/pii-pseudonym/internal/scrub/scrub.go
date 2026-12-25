// SPDX-License-Identifier: Apache-2.0

// Package scrub finds the identifiers in a text and puts a pseudonym in the place of each
// (ADR-066 decision 14). It knows e-mail addresses, telephone numbers, IP addresses, bearer
// tokens and key material, and the patterns that it is given.
//
// It does not know the names of persons in prose, nor a login, a street or a number that only
// its reader can tell from another one, such as a telephone number written as ten digits and
// nothing more, nor a part of a private key that holds neither its first line nor its last. A pattern of the row config names what a site has of these; what no pattern can
// say needs a step that a model takes, and the platform has none.
package scrub

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base32"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The kinds that are known without a pattern.
const (
	email = "email"
	phone = "phone"
	ip    = "ip"
	token = "token"
	key   = "key"
)

// SaltBytes is the length of a salt.
const SaltBytes = 32

// span is an identifier in a text, from start to end, by the form that all its spellings share.
type span struct {
	start, end int
	kind, form string
}

// Scrubber finds the identifiers of a set of patterns. It is safe for concurrent use.
type Scrubber struct {
	eye
	find  []finder
	again *regexp.Regexp // a pseudonym
}

// finder finds the identifiers of a kind in those views of a text that show it whole.
type finder struct {
	in   func(string) []span
	over func(views) []view
}

// An identifier that the text around it tells from a word is looked for with the escapes of a URL
// decoded. A credential may hold such an escape, and a pattern of the site any other one, so these
// are looked for in the text with the escape too.
func inWords(v views) []view  { return v.quoted }
func inFields(v views) []view { return slices.Concat(v.plain, v.quoted) }
func inAll(v views) []view    { return slices.Concat(v.written, v.plain, v.quoted) }

// Pattern is a pattern of the row config: what re matches is an identifier of kind. It is matched
// against the text as it is written, and with its escapes decoded.
type Pattern struct {
	Kind string `json:"kind"`
	RE   string `json:"re"`
}

// New returns the scrubber of the known kinds and patterns. The spellings of a pattern of a
// known kind share one form as those of that kind do.
func New(patterns []Pattern) (*Scrubber, error) {
	s := &Scrubber{eye: newEye(), find: []finder{{matches(email, emailRE), inWords}, {addresses(), inWords}, {phones(), inWords},
		{matches(token, bearerRE, schemeRE, jwtRE, tokenRE), inFields}, {matches(key, pemRE, pemEndRE, keyRE, userinfoRE), inFields}}}
	kinds := []string{email, phone, ip, token, key}
	kindRE := regexp.MustCompile(`^[a-z][a-z0-9]{0,15}$`)
	// Texts in which a pattern that can match nothing does.
	probes := []string{"", "a", "a b\n1.", " \n"}
	for i, p := range patterns {
		re, err := regexp.Compile(p.RE)
		switch {
		case !kindRE.MatchString(p.Kind):
			return nil, fmt.Errorf("patterns[%d]: the kind %q is not a letter and up to 15 letters and digits, in lower case", i, p.Kind)
		case err != nil:
			return nil, fmt.Errorf("patterns[%d]: %w", i, err)
		case slices.ContainsFunc(probes, func(t string) bool {
			return slices.ContainsFunc(re.FindAllStringIndex(t, -1), func(at []int) bool { return at[0] == at[1] })
		}):
			return nil, fmt.Errorf("patterns[%d]: %q matches the empty string", i, p.RE)
		}
		kinds = append(kinds, p.Kind)
		s.find = append(s.find, finder{over: inAll, in: func(text string) (out []span) {
			for _, at := range re.FindAllStringIndex(text, -1) {
				out = append(out, span{at[0], at[1], p.Kind, form(p.Kind, text[at[0]:at[1]])})
			}
			return out
		}})
	}
	s.again = regexp.MustCompile(`(?:` + strings.Join(kinds, "|") + `)-[a-z2-7]{16}`)
	return s, nil
}

// A pseudonym can make an identifier of the text beside it, which the next round finds. A text of
// no ill will is done after two rounds, and a chain of identifiers loses a link in each. So after
// chained rounds one takes whole words, after as many again all up to the next white space, and
// then whole lines. After rounds the text is one identifier: whoever writes a text cannot make one
// that is refused.
const (
	chained = 3
	rounds  = 4 * chained
)

// ends are the signs that an identifier reaches to in a round, "" for one that takes no more than
// itself. No pseudonym holds one.
func ends(round int) string {
	return []string{"", " \t\r\n\"'<>\\", " \t\r\n", "\r\n"}[min(round/chained, 3)]
}

// Scrub returns text with a pseudonym under salt for each identifier. It goes on until it finds
// none: so what it returns holds none, and a second Scrub changes nothing. Its one error is that
// of ctx.
//
// ponytail: each round runs every pattern over the whole text, about 0.2 s for 100 KiB. Look in
// the second round near the pseudonyms alone when a run of the model gateway shows it.
func (s *Scrubber) Scrub(ctx context.Context, salt []byte, text string) (string, error) {
	for round := 0; ; round++ {
		spans, err := s.spans(ctx, text, ends(round))
		if err != nil {
			return "", err
		}
		if len(spans) == 0 {
			return text, nil
		}
		if round == rounds {
			return pseudonym(salt, spans[0].kind, text), nil
		}
		var b strings.Builder
		at := 0
		for _, f := range spans {
			b.WriteString(text[at:f.start])
			b.WriteString(pseudonym(salt, f.kind, f.form))
			at = f.end
		}
		b.WriteString(text[at:])
		text = b.String()
	}
}

// pseudonym is the kind and 80 bits of the HMAC of the kind and the form under the salt.
func pseudonym(salt []byte, kind, form string) string {
	mac := hmac.New(sha256.New, salt)
	mac.Write([]byte(kind + "\x00" + form))
	return kind + "-" + strings.ToLower(base32.StdEncoding.EncodeToString(mac.Sum(nil)[:10]))
}

// spans returns the identifiers of text in their order, none of which touches another. One
// inside another one is part of it. Of two that overlap neither may leave, so they are one, of
// the kind of the first. What lies inside a pseudonym is no identifier. Each reaches to the
// signs of ends on either side.
func (s *Scrubber) spans(ctx context.Context, text, ends string) ([]span, error) {
	var found []span
	seen := s.look(text)
	for _, f := range s.find {
		last := ""
		for i, v := range f.over(seen) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if i > 0 && v.text == last {
				continue
			}
			last = v.text
			for _, at := range f.in(v.text) {
				at.start, at.end = v.start(at.start), v.start(at.end)
				at.end = at.start + len(strings.TrimRight(text[at.start:at.end], hidden))
				found = append(found, at)
			}
		}
	}
	done := s.again.FindAllStringIndex(text, -1)
	found = slices.DeleteFunc(found, func(f span) bool {
		i := sort.Search(len(done), func(i int) bool { return done[i][1] >= f.end })
		return f.start == f.end || i < len(done) && done[i][0] <= f.start
	})
	for i := range found {
		if f := &found[i]; ends != "" {
			f.start = strings.LastIndexAny(text[:f.start], ends) + 1 // each of ends is one byte long
			if n := strings.IndexAny(text[f.end:], ends); n >= 0 {
				f.end += n
			} else {
				f.end = len(text)
			}
			f.form = text[f.start:f.end]
		}
	}
	slices.SortStableFunc(found, func(a, b span) int { return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(b.end, a.end)) })
	var out []span
	for _, f := range found {
		last := len(out) - 1
		switch {
		case last < 0 || f.start >= out[last].end:
			out = append(out, f)
		case f.end > out[last].end:
			out[last].end = f.end
			out[last].form = text[out[last].start:f.end]
		}
	}
	return out, nil
}

// form is what the spellings of one identifier share.
func form(kind, text string) string {
	switch kind {
	case email:
		return strings.ToLower(strings.ReplaceAll(text, `\`, "")) // before a quote
	case phone:
		return strings.Map(func(r rune) rune {
			if !unicode.IsDigit(r) {
				return -1
			}
			return r
		}, text)
	case ip:
		if a, err := netip.ParseAddr(text); err == nil {
			return a.Unmap().WithZone("").String()
		}
	}
	return text
}

// The parts of the patterns below: a letter or a digit of any script with its marks, and the
// signs that stand between a scheme and its credential, in JSON at any depth, YAML, a header, a
// query or a list of Go. spaced is a letter or a mark that is not of unspaced.
const (
	alnum  = `\p{L}\p{N}\p{M}`
	spaced = `(?:[^\P{L}` + unspaced + `]|[^\P{M}` + unspaced + `])`
	is     = `\\*["']?\s*(?:[:=]|%3[Dd])\s*\[?\s*\\*["']?`
)

// The patterns of the known kinds. Where one has a group, the group is the identifier.
const (
	// An address is a local part, "@", and a domain with a dot, or a domain literal. A local part
	// without quotes ends at "=", "&", "/" and the like, which stand before an address in a query
	// more often than in one. It is of unspaced letters alone or begins with another one, and the
	// last label is of the one or the other: so the prose that stands against an address is no
	// part of it.
	emailRE = `(?:"(?:[^"\\\r\n]|\\.)+"|\\+"[^"\\\r\n]+\\+"|(?:` + spaced + `|[\p{N}_+])(?:[` + alnum + `_+.'-]*[` + alnum + `_+.-])?` +
		`|[` + unspaced + `](?:[` + unspaced + `\p{N}_+.-]*[` + unspaced + `\p{N}_+-])?)@` +
		`(?:(?:[` + alnum + `](?:[` + alnum + `_-]*[` + alnum + `])?\.)+(?:` + spaced + `{2,}|[` + unspaced + `]{2,}|xn--[A-Za-z0-9-]*[A-Za-z0-9])|\[[^\]\s]+\])`

	// A credential behind the scheme Bearer or in an Authorization header, a JWS or JWE in its
	// compact form, and the value of a field that is named as a token. A field that is named
	// token and no more is left, since a page holds the link of its acknowledgement
	// (06-c3-chatops-oncall.md section 9.4).
	bearerRE = `(?i)\bbearer(?:\s|%20|\+)+([A-Za-z0-9._~+/-]{7,}[A-Za-z0-9_~+/-]=*)`
	schemeRE = `(?i)\b(?:proxy-)?authorization` + is + `(?:bearer|basic|token|negotiate|apikey)\s+([^\s"',;&<>()]*[^\s"',;&<>().\\\]])`
	jwtRE    = `\beyJ[A-Za-z0-9_-]{8,}(?:(?:\.[A-Za-z0-9_-]*){4}|(?:\.[A-Za-z0-9_-]*){2})`
	tokenRE  = `(?i)(?:\b|_)(?:access|refresh|id|auth|session|bearer)[_-]?token` + is + `([A-Za-z0-9._~+/%-]{7,}[A-Za-z0-9_~+/%-]=*)`

	// A private key in PEM, whole or cut off on either side, the value of a field that is named as
	// a key or a secret of a client, and the password of a URL, up to the last "@" before a slash.
	pemRE = `-----BEGIN (?:[A-Z0-9 ]+ )?PRIVATE KEY(?: BLOCK)?-----` +
		`(?:(?s:.*?)-----END (?:[A-Z0-9 ]+ )?PRIVATE KEY(?: BLOCK)?-----|[A-Za-z0-9+/=:,\s-]*)`
	pemEndRE   = `(?:[A-Za-z0-9+/=]{16,}\s+)*[A-Za-z0-9+/=]+(?:\s+-----END (?:[A-Z0-9 ]+ )?PRIVATE KEY(?: BLOCK)?-----)+`
	keyRE      = `(?i)(?:api|access|secret|private|signing|encryption|client|account|shared)[_-]?(?:access[_-]?)?(?:key|secret)` + is + `([A-Za-z0-9._~+/%-]{7,}[A-Za-z0-9_~+/%-]=*)`
	userinfoRE = `://[^/\s:@"']*:([^/\s"']+)@`
)

// matches returns the find of the patterns of kind that need no other check.
func matches(kind string, patterns ...string) func(string) []span {
	var res []*regexp.Regexp
	for _, p := range patterns {
		res = append(res, regexp.MustCompile(p))
	}
	return func(text string) (out []span) {
		for _, re := range res {
			for _, at := range re.FindAllStringSubmatchIndex(text, -1) {
				at = at[len(at)-2:] // the group, or the whole match
				out = append(out, span{at[0], at[1], kind, form(kind, text[at[0]:at[1]])})
			}
		}
		return out
	}
}

// opens reports whether no word runs into text[at:], and closes whether none runs out of
// text[:at].
func opens(text string, at int) bool {
	r, _ := utf8.DecodeLastRuneInString(text[:at])
	return at == 0 || !word(r)
}

func closes(text string, at int) bool {
	r, _ := utf8.DecodeRuneInString(text[at:])
	return at == len(text) || !word(r)
}

// A telephone number is international, with "+" or "00", in one run or in groups; national in
// groups, from a trunk 0 or as 3, 3 and 4 digits, where the first group may stand in brackets; a
// trunk 0 and nine or ten more digits; or what stands behind tel:. A run of digits without one of
// these is a time, a size or an id more often than a number to call.
//
// ponytail: a group of digits that stands one separator behind a number in groups is taken for
// its end, so the number has another pseudonym there. The numbering plan of each country is the
// cure.
const (
	sep     = `[ .()/\x{a0}\x{202f}\x{2010}-\x{2015}-]`
	dash    = `[ .\x{a0}\x{202f}\x{2010}-\x{2015}-]`
	phoneRE = `(?i:\btel:)\+?[\d.()-]{2,24}\d` +
		`|(?:\+|\b00)(?:[1-9]\d{7,14}|[1-9]\d{0,6}(?:` + sep + `{1,3}\d{1,14}){1,6})` +
		`|\((?:\+|00)[1-9]\d{0,2}\)(?:` + sep + `{0,3}\d{1,14}){1,6}` +
		`|\(0[1-9]\d{0,3}\)` + dash + `?\d{2,8}(?:` + dash + `\d{2,8}){0,3}` +
		`|(?:\b1` + dash + `)?(?:\(\d{3}\)` + dash + `?|\b\d{3}` + dash + `)\d{3}` + dash + `\d{4}` +
		`|\b0[1-9]\d{8,9}|\b0[1-9]\d{0,3}(?:(?: \d{2,8}){1,4}|(?:-\d{2,8}){1,4}|(?:\.\d{2,8}){1,4}|/\d{4,9}(?:[ -]\d{1,5}){0,2})`
)

// signedRE is a number with a sign that is no telephone number: no country has a code of one digit
// but 1 and 7, nor a longer one that begins with these, and both have ten digits behind it, of which
// the first is no 0 or 1 behind a 1. Others that a country can have, as +1.2025550142, are taken.
const signedRE = `^\+(?:(?:[2-689]|[17]\d{1,2})\.\d+|[17]\.(?:\d{1,9}|\d{11,})|1[ .][01]\d{9})$`

func phones() func(string) []span {
	re, signed := regexp.MustCompile(phoneRE), regexp.MustCompile(signedRE)
	return func(text string) []span { return phonesIn(re, signed, text) }
}

func phonesIn(re, signed *regexp.Regexp, text string) (out []span) {
	for at := 0; at < len(text); {
		m := re.FindStringIndex(text[at:])
		if m == nil {
			break
		}
		start, end, least := at+m[0], at+m[1], 8
		at = start + 1
		first := strings.TrimPrefix(text[start:end], "(")
		switch {
		case text[start] == 't' || text[start] == 'T':
			start, least = start+len("tel:"), 3
		case first[0] == '0' && first[1] != '0':
			least = 9 // with 8 it is a day, a month and a year
		}
		if text[start] != '+' && text[start] != '(' && !opens(text, start) {
			continue
		}
		for end > start { // to the last group that ends, with 15 digits at most (E.164)
			n := len(form(phone, text[start:end]))
			if n < least {
				break
			}
			mere := n == end-start
			if mere && text[start] == '0' && start > 1 && text[start-1] == '.' && numeral(text[start-2]) {
				break // the fraction of a measurement
			}
			// A letter may follow a number in groups, as in 555-0142x5, and not a mere run.
			runs := closes(text, end) || !mere && !numeral(text[end])
			if n <= 15 && runs {
				if least == 3 || !signed.MatchString(text[start:end]) { // which may hold a number of a trunk 0
					out, at = append(out, span{start, end, phone, form(phone, text[start:end])}), end
				}
				break
			}
			end = start + max(0, strings.LastIndexFunc(text[start:end], func(r rune) bool { return !unicode.IsDigit(r) }))
			end = start + len(strings.TrimRightFunc(text[start:end], func(r rune) bool { return !unicode.IsDigit(r) }))
		}
	}
	return out
}

// addresses finds the IP addresses. A run of five numbers with dots between is an IPv4 address and
// a port, as tcpdump prints them, but for the object ids of the internet; one of more is an object
// id or a version. "::" with nothing around it is a sign of some language.
func addresses() func(string) []span {
	re := regexp.MustCompile(`\d+(?:\.\d+)*`)
	return func(text string) []span { return addressesIn(re, text) }
}

func addressesIn(re *regexp.Regexp, text string) (out []span) {
	for at := 0; at < len(text); {
		m := re.FindStringIndex(text[at:])
		if m == nil {
			break
		}
		start, end := at+m[0], at+m[1]
		at = end
		if dot := strings.LastIndexByte(text[start:end], '.'); strings.Count(text[start:end], ".") == 4 && !strings.HasPrefix(text[start:end], "1.3.6.1.") {
			if _, err := strconv.ParseUint(text[start+dot+1:end], 10, 16); err == nil {
				end = start + dot
			}
		}
		if a, ok := ipv4(text[start:end]); ok && opens(text, start) && closes(text, end) {
			out = append(out, span{start, end, ip, a})
		}
	}
	for at := 0; at < len(text); at++ {
		if !strings.Contains(text[at:min(at+5, len(text))], ":") || !hexOrColon(text[at]) || !opens(text, at) {
			continue
		}
		end := at
		for end < len(text) && (hexOrColon(text[end]) || text[end] == '.') {
			end++
		}
		for end = min(end, at+45); end > at+2; end-- { // 45 is the longest form
			if !closes(text, end) {
				continue
			}
			if a, err := netip.ParseAddr(text[at:end]); err == nil {
				out = append(out, span{at, end, ip, a.Unmap().String()})
				at = end - 1
				break
			}
		}
	}
	return out
}

func numeral(c byte) bool { return '0' <= c && c <= '9' }

func hexOrColon(c byte) bool {
	return c == ':' || numeral(c) || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

// ipv4 reads four numbers up to 255, each of which may be padded with zeros.
func ipv4(text string) (string, bool) {
	parts := strings.Split(text, ".")
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 8)
		if err != nil || len(p) > 3 {
			return "", false
		}
		parts[i] = strconv.FormatUint(n, 10)
	}
	return strings.Join(parts, "."), len(parts) == 4
}
