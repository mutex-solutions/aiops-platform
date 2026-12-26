// SPDX-License-Identifier: Apache-2.0

package core

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Digests returns the digest of a tool list and that of each tool in it, by name (ADR-047 decision
// 76). The first is over a JSON array sorted by name, with an object for each tool: name, title,
// description, inputSchema, outputSchema and annotations, each where the server gives it. A hint of
// the annotations that is absent has the default that the protocol gives it, so a server that starts
// to write one down has the same digest. The JSON has sorted keys and no blanks, and escapes nothing
// that JSON lets stand but U+2028 and U+2029.
func Digests(list []*mcp.Tool) (whole string, each map[string]string) {
	each = map[string]string{}
	texts := make([][]byte, 0, len(list))
	for _, t := range slices.SortedStableFunc(slices.Values(list), func(a, b *mcp.Tool) int { return cmp.Compare(nameOf(a), nameOf(b)) }) {
		texts = append(texts, canonical(fields(t)))
		each[nameOf(t)] = digest(texts[len(texts)-1])
	}
	return digest(slices.Concat([]byte("["), bytes.Join(texts, []byte(",")), []byte("]"))), each
}

// Recorded is what a recorded tool list says: its digest, that of each tool of it, and for each tool
// that says of itself that it writes how it says so.
type Recorded struct {
	Digest string
	Each   map[string]string
	Writes map[string]string
}

// Read reads the tools of a recorded list as a row does those of its server.
func Read(list []byte) (Recorded, error) {
	var all []*mcp.Tool
	if err := json.Unmarshal(list, &all); err != nil {
		return Recorded{}, fmt.Errorf("the tool list does not read: %w", err)
	}
	r := Recorded{Writes: map[string]string{}}
	r.Digest, r.Each = Digests(all)
	for _, t := range all {
		if t == nil || t.Name == "" {
			return Recorded{}, errors.New("the tool list has a tool with no name")
		}
		if why := writes(t); why != "" {
			r.Writes[t.Name] = why
		}
	}
	return r, nil
}

func nameOf(t *mcp.Tool) string {
	if t == nil {
		return ""
	}
	return t.Name
}

func fields(t *mcp.Tool) any {
	if t == nil {
		return nil
	}
	m := map[string]any{"name": t.Name}
	for k, v := range map[string]string{"title": t.Title, "description": t.Description} {
		if v != "" {
			m[k] = v
		}
	}
	for k, v := range map[string]any{"inputSchema": t.InputSchema, "outputSchema": t.OutputSchema} {
		if v != nil {
			m[k] = v
		}
	}
	if a := t.Annotations; a != nil {
		hint := func(p *bool) bool { return p == nil || *p }
		hints := map[string]any{"readOnlyHint": a.ReadOnlyHint, "idempotentHint": a.IdempotentHint,
			"destructiveHint": hint(a.DestructiveHint), "openWorldHint": hint(a.OpenWorldHint)}
		if a.Title != "" {
			hints["title"] = a.Title
		}
		m["annotations"] = hints
	}
	return m
}

func canonical(v any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(v) // it came out of JSON
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// differ names the tools of the live list that are not as they were recorded.
func differ(known, live map[string]string) string {
	names := func(what string, from map[string]string, is func(string) bool) (out []string) {
		var found []string
		for _, n := range slices.Sorted(maps.Keys(from)) {
			if is(n) {
				found = append(found, fmt.Sprintf("%.64q", n))
			}
		}
		if most := 20; len(found) > most {
			found = append(found[:most], fmt.Sprintf("and %d more", len(found)-most))
		}
		if len(found) > 0 {
			out = []string{what + " " + strings.Join(found, ", ")}
		}
		return out
	}
	if len(known) == 0 {
		return strings.Join(append([]string{"which tools differ is not known, since the row has no toolDigests"}, names("it lists", live, func(string) bool { return true })...), "; ")
	}
	said := slices.Concat(
		names("it changed", live, func(n string) bool { return known[n] != "" && known[n] != live[n] }),
		names("it is new that it lists", live, func(n string) bool { return known[n] == "" }),
		names("it lists no more", known, func(n string) bool { return live[n] == "" }))
	if len(said) == 0 {
		return "toolDigests are those of the live list and not of the recorded one"
	}
	return strings.Join(said, "; ")
}

// verbs are words of a name that say of a tool that it changes something.
const verbs = " ack acknowledge add append apply approve archive assign cancel clear close comment commit cordon create delete deploy destroy disable drain drop edit enable escalate evict exec execute grant " +
	"import insert invite kill merge modify move mute notify patch pause post promote publish purge push put reboot remove rename reopen replace reply rerun reset resolve restart restore resume revert revoke rollback " +
	"rotate run save scale send set shutdown silence snooze start stop submit suppress suspend sync taint terminate trigger truncate uncordon unmute untaint update upload upsert write "

// words are those of name, in lower case: names are written as create_issue, issueCreate and HTTPPost.
func words(name string) (out []string) {
	for _, w := range regexp.MustCompile(`[A-Z]*[a-z]+|[A-Z]+`).FindAllString(name, -1) {
		if high := len(w) - len(strings.TrimLeft(w, "ABCDEFGHIJKLMNOPQRSTUVWXYZ")); high > 1 && high < len(w) {
			out, w = append(out, strings.ToLower(w[:high-1])), w[high-1:]
		}
		out = append(out, strings.ToLower(w))
	}
	return out
}

// writes says why the name or the annotations of t say that it writes, "" where they do not. The
// check of a pack refuses such a tool too (07-c4-plugin-sdk.md section 8.3), and a row that a site
// wrote itself has met no such check. By the protocol destructiveHint and idempotentHint have a meaning
// for a tool that is not read-only alone, so a server that gives one says that the tool writes. A name
// that says so of a tool that reads, such as get_last_update, is for reads of the config.
func writes(t *mcp.Tool) string {
	if a := t.Annotations; a != nil && !a.ReadOnlyHint && (a.DestructiveHint != nil || a.IdempotentHint) {
		return "its annotations say that it changes things"
	}
	for _, w := range words(t.Name) {
		if strings.Contains(verbs, " "+w+" ") {
			return fmt.Sprintf("its name has the word %q", w)
		}
	}
	return ""
}

// params makes the parameters of a tool out of the input schema of the server, in the keywords that
// the check of a call knows (ADR-052 decision 2). A reference is replaced by what it refers to, and
// an alternative with null by the other side. Every other rule goes into the description of the value
// that it is about: the model reads it there, and the server holds the call to it.
func params(input any) any {
	root, _ := input.(map[string]any)
	out := (&reader{root: root}).schema(input, 0, nil)
	if out["type"] == nil {
		out["type"] = "object"
	}
	return out
}

type reader struct {
	root map[string]any
	made int // the schemas of the result
}

const (
	// deepest is how far down a schema is read.
	deepest = 8
	// maxParams is the size of the largest parameters of a tool, which go to the model with each
	// request that offers it.
	maxParams = 32 << 10
)

// schema converts v, which stands below the references of open. The one that a reference refers to
// again on its way down says so and ends there.
func (r *reader) schema(v any, depth int, open []string) map[string]any {
	m, _ := v.(map[string]any) // the schema true allows everything, as an empty one does
	out, rest := map[string]any{}, map[string]any{}
	if r.made++; depth > deepest || r.made > maxParams/2 { // that many are past the bound in any case
		return out
	}
	m, open = r.unfold(m, open)
	for k, x := range m {
		switch k {
		case "required", "enum", "minimum", "maximum", "title", "description", "default", "examples", "deprecated", "readOnly", "writeOnly", "$comment", "$schema":
			out[k] = x // those that tools.ToolSpec.CheckArgs holds a call to, and the annotations
		case "const":
			out["enum"] = []any{x}
		case "properties":
			props := map[string]any{}
			if of, ok := x.(map[string]any); ok {
				for name, p := range of {
					props[name] = r.schema(p, depth+1, open)
				}
			}
			out[k] = props
		case "items", "additionalProperties":
			switch x.(type) {
			case map[string]any:
				out[k] = r.schema(x, depth+1, open)
			case bool:
				if k != "items" {
					out[k] = x
				}
			default:
				rest[k] = x
			}
		case "type":
			if one := single(x); one != "" {
				out[k] = one
			} else {
				rest[k] = x
			}
		case "pattern":
			if p, ok := x.(string); ok {
				if _, err := regexp.Compile(p); err == nil {
					out[k] = p
					break
				}
			}
			rest[k] = x // another dialect of regular expressions
		case "$defs", "definitions", "$id", "$anchor":
		default:
			rest[k] = x
		}
	}
	if len(rest) > 0 {
		said, _ := out["description"].(string)
		out["description"] = strings.TrimSpace(said + " The server also holds it to " + string(canonical(rest)))
	}
	return out
}

// unfold puts what m refers to, and the one alternative of m that is not null, into m. It returns the
// references that are open below it too.
func (r *reader) unfold(m map[string]any, open []string) (map[string]any, []string) {
	into := func(what map[string]any, but string) map[string]any {
		out := maps.Clone(what)
		for k, x := range m {
			if k != but {
				out[k] = x
			}
		}
		return out
	}
	for range deepest {
		if ref, _ := m["$ref"].(string); ref != "" {
			at := any(r.root)
			path, inside := strings.CutPrefix(ref, "#/")
			for _, part := range strings.Split(path, "/") {
				of, _ := at.(map[string]any)
				at = of[strings.NewReplacer("~1", "/", "~0", "~").Replace(part)]
			}
			if to, ok := at.(map[string]any); ok && inside {
				if slices.Contains(open, ref) {
					again := map[string]any{"description": "It has the same form as the one around it that it refers to."}
					if one := single(to["type"]); one != "" {
						again["type"] = one
					}
					return again, open
				}
				m, open = into(to, "$ref"), append(slices.Clip(open), ref)
				continue
			}
		}
		k := "anyOf"
		if m[k] == nil {
			k = "oneOf"
		}
		all, _ := m[k].([]any)
		some := slices.DeleteFunc(slices.Clone(all), func(x any) bool {
			of, _ := x.(map[string]any)
			return of["type"] == "null"
		})
		if len(some) == 1 {
			if one, ok := some[0].(map[string]any); ok {
				m = into(one, k)
				continue
			}
		}
		break
	}
	return m, open
}

// single is the one type of a "type", null apart, or "".
func single(x any) string {
	if s, ok := x.(string); ok {
		return s
	}
	list, _ := x.([]any)
	list = slices.DeleteFunc(slices.Clone(list), func(t any) bool { return t == "null" })
	if len(list) != 1 {
		return ""
	}
	s, _ := list[0].(string)
	return s
}
