// SPDX-License-Identifier: Apache-2.0

package launch

import (
	"fmt"
	"strings"
	"unicode"
)

// The rule of the name of a third party's plugin (08-profiles-roadmap-adrs.md section 5.2,
// T7), which the lint of plugin check and that of the index both hold (added at 0.9;
// ADR-067 decision 16). It is code that both reach: the launcher has the one, and the
// operations plugin, which imports no launcher, the other.

// NameWords returns the lowercase words of s, split at every rune that is not a letter or
// a digit.
// ponytail: a mark is found as a whole word, so a combined form such as two marks run
// together passes; a substring match would flag ordinary words that hold a mark.
func NameWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// NameForm returns what is wrong with the name, the part of an id after its owner, and the
// title of a third party's plugin that integrates each of systems.
func NameForm(name, title string, systems []string) []string {
	var out []string
	for _, s := range systems {
		if !strings.HasSuffix(name, "-"+s) || strings.Count(name, s) != 1 {
			out = append(out, fmt.Sprintf("the name %q of a plugin that integrates %s is not <contribution noun>-%s or connector-%s, with the system once, after the noun (T7)", name, s, s, s))
		}
		if !strings.Contains(strings.ToLower(title), " for "+s) {
			out = append(out, fmt.Sprintf("the title %q does not read \"... for %s\", with the mark after \"for\" (T7)", title, s))
		}
	}
	return out
}

// Fenced is the registry whose contributors reach the network by a sidecar of their own row alone,
// since a model steers what they do: gate check 7 and step 1 of plugin check hold it (ADR-051
// decision 10).
const Fenced = "harnesses"
