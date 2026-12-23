// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// readSeed reads the file p of --seed of plugin check, pack, verify and smoke, or the empty seed where p is "": one JSON
// object of a launch.Seed, in a regular file that its owner alone may read, since it holds
// secrets (ADR-041, the addition of 2026-12-23 under decision 35).
func readSeed(p string) (s launch.Seed, err error) {
	if p == "" {
		return s, nil
	}
	if err := absolute("the seed", p); err != nil {
		return s, err
	}
	st, err := os.Stat(p)
	switch {
	case err != nil:
		return s, usage("the seed: %v", err)
	case !st.Mode().IsRegular():
		return s, usage("the seed %s is no regular file", p)
	case st.Mode().Perm()&0o077 != 0:
		return s, usage("the seed %s has the mode %#o, and it holds secrets: give it the mode 0600", p, st.Mode().Perm())
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return s, usage("the seed: %v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return launch.Seed{}, usage("%s is no seed: %v", p, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return launch.Seed{}, usage("the seed %s is more than one JSON object", p)
	}
	return s, nil
}

// remoteSeed is the usage error of a seed for code that is not remote.
func remoteSeed() error {
	return usage("--seed is for a plugin of the runtime remote alone, whose callbacks the fakes of the run answer")
}

const (
	hiddenSecret = "[secret]"
	// longSecret is the length in bytes from which a value is taken out of the middle of a
	// word too. A shorter one inside a word says nothing of the secret.
	longSecret = 8
)

// secretValues are the values of the secrets of s as a text may hold them, the longest that
// fits first: as they are, and as Go quotes them.
func secretValues(s launch.Seed) (values []string) {
	for _, v := range s.Secrets {
		if quoted := strconv.Quote(v); v != "" {
			values = append(values, v, quoted[1:len(quoted)-1])
		}
	}
	slices.SortFunc(values, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	return values
}

// hideInError takes the values of the secrets of s out of the text of err.
func hideInError(err error, s launch.Seed) error {
	if err == nil {
		return nil
	}
	if text := hide(err.Error(), secretValues(s)); text != err.Error() {
		return hidden{text, err}
	}
	return err
}

type hidden struct {
	text string
	err  error
}

func (h hidden) Error() string { return h.text }
func (h hidden) Unwrap() error { return h.err }

// hideSecrets takes the values of the secrets of s out of the texts of rep: each diagnostic
// and each argument of a callback, but for the name of a secret in a callback of secrets.
func hideSecrets(rep *def.CheckReport, s launch.Seed) {
	values := secretValues(s)
	for _, st := range rep.Steps {
		for i := range st.Diagnostics {
			st.Diagnostics[i].Text = hide(st.Diagnostics[i].Text, values)
		}
	}
	for _, c := range rep.Calls {
		for i, arg := range c.Args {
			if _, name := s.Secrets[arg]; !name || c.Definition != "secrets" {
				c.Args[i] = hide(arg, values)
			}
		}
	}
}

func hide(text string, values []string) string {
	var out strings.Builder
	for i := 0; i < len(text); {
		n := 0
		for _, v := range values {
			if strings.HasPrefix(text[i:], v) && (len(v) >= longSecret || !inWord(text[:i], text[i+len(v):])) {
				n = len(v)
				out.WriteString(hiddenSecret)
				break
			}
		}
		if n == 0 {
			out.WriteByte(text[i])
			n = 1
		}
		i += n
	}
	return out.String()
}

// inWord says whether a letter or a digit is at the end of before or the start of after.
func inWord(before, after string) bool {
	a, _ := utf8.DecodeLastRuneInString(before)
	b, _ := utf8.DecodeRuneInString(after)
	return unicode.IsLetter(a) || unicode.IsDigit(a) || unicode.IsLetter(b) || unicode.IsDigit(b)
}
