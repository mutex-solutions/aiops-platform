// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"

	"go.yaml.in/yaml/v3"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// ActPath is the home-relative path of a kept departure.
func ActPath(profile, name string) (string, error) {
	if err := def.ProfileName(profile); err != nil {
		return "", err
	}
	if len(name) != 64 {
		return "", fmt.Errorf("%w: the settings record name must be 64 hex digits", def.ErrUsage)
	}
	if _, err := hex.DecodeString(name); err != nil {
		return "", fmt.Errorf("%w: the settings record name must be 64 hex digits", def.ErrUsage)
	}
	return def.KeptSettings(profile, name), nil
}

// Back holds only the departures Configure can write, with slots among items it leaves alone.
type Back struct {
	Rows   []string
	Items  []savedItem
	Fields []string `yaml:",omitempty"` // rows edited by field, even inside an existing config
}

type savedItem struct {
	Before int
	Order  []string `yaml:",omitempty"`
	Patch  yaml.Node
}

func rowNames(rows []def.RowConfig) []string {
	names := make([]string, 0, len(rows))
	for _, r := range rows {
		names = append(names, r.Row)
	}
	slices.Sort(names)
	return names
}

func departure(k string) bool { return k == "config" || k == "set" || k == "enabled" }

func hasDeparture(n *yaml.Node) bool {
	return member(n, "config") != nil || member(n, "set") != nil || member(n, "enabled") != nil
}

const backLimit = 8 * layerLimit

// Keep captures the selected departures, including rows that have none yet.
func (l *Layer) Keep(rows []def.RowConfig, back *Back) ([]byte, error) {
	b := Back{Rows: rowNames(rows)}
	for _, q := range rows {
		if len(q.Set)+len(q.Unset) != 0 || back != nil && slices.Contains(back.Fields, q.Row) {
			b.Fields = append(b.Fields, q.Row)
		}
	}
	before := 0
	for _, it := range l.items().Content {
		if !b.hasRow(nameOf(it)) || !hasDeparture(it) {
			before++
			continue
		}
		p := *it
		p.Content = nil
		for i := 0; i+1 < len(it.Content); i += 2 {
			if k := it.Content[i].Value; k == "id" || departure(k) {
				p.Content = append(p.Content, it.Content[i:i+2]...)
			}
		}
		e := savedItem{Before: before, Patch: p}
		if len(p.Content) != len(it.Content) {
			e.Order = keys(it)
			before++
		}
		b.Items = append(b.Items, e)
	}
	data, err := yaml.Marshal(b)
	if err != nil || len(data) > backLimit {
		return nil, fmt.Errorf("%w: cannot save the settings departures", def.ErrRefused)
	}
	return data, nil
}

// ReadBack reads a record for exactly the rows that the request names.
func (l *Layer) ReadBack(path string, rows []def.RowConfig) (*Back, error) {
	invalid := fmt.Errorf("%w: the saved settings do not hold the requested rows", def.ErrRefused)
	for _, r := range rows {
		if r.Config != "" || len(r.Set) != 0 || len(r.Unset) != 0 {
			return nil, configFault(r.Row, "", "A restore takes only the row and its digest.")
		}
	}
	if err := actDir(path); err != nil {
		return nil, invalid
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, invalid
	}
	data, err := readBounded(path, backLimit)
	if err != nil {
		return nil, invalid
	}
	node, err := document(data)
	if err != nil || !safeSavedNode(node, -5) {
		return nil, invalid
	}
	doc := yaml.NewDecoder(bytes.NewReader(data))
	doc.KnownFields(true)
	var b Back
	var next yaml.Node
	if err := doc.Decode(&b); err != nil || doc.Decode(&next) != io.EOF || !slices.Equal(rowNames(rows), b.Rows) {
		return nil, invalid
	}
	prev := 0
	for i := range b.Items {
		it := &b.Items[i]
		if it.Before < prev || it.Before > layerLimit || !b.hasRow(nameOf(&it.Patch)) || !hasDeparture(&it.Patch) || !safePatch(&it.Patch) {
			return nil, invalid
		}
		prev = it.Before
		if len(it.Order) != 0 {
			prev++
		}
	}
	return &b, nil
}

func (b *Back) hasRow(row string) bool {
	_, ok := slices.BinarySearch(b.Rows, row)
	return ok
}

func safePatch(n *yaml.Node) bool {
	seen := map[string]bool{}
	for _, k := range keys(n) {
		if seen[k] || k != "id" && !departure(k) {
			return false
		}
		seen[k] = true
	}
	if seen["config"] && seen["set"] || seen["set"] && len(keys(member(n, "set"))) == 0 {
		return false
	}
	if v := member(n, "enabled"); v != nil && (v.Kind != yaml.ScalarNode || v.Style != 0 || v.ShortTag() != "!!bool") {
		return false
	}
	return safeSavedNode(n, 0)
}

func safeSavedNode(n *yaml.Node, depth int) bool {
	if n.Kind == yaml.AliasNode || n.Anchor != "" || n.Style&yaml.TaggedStyle != 0 || depth > 33 {
		return false
	}
	for _, child := range n.Content {
		if !safeSavedNode(child, depth+1) {
			return false
		}
	}
	return true
}

func (b *Back) restore(seq *yaml.Node) {
	seq.Content = slices.DeleteFunc(seq.Content, func(it *yaml.Node) bool {
		if !b.hasRow(nameOf(it)) || !hasDeparture(it) {
			return false
		}
		for _, k := range []string{"config", "set", "enabled"} {
			setMember(it, k, nil)
		}
		return len(it.Content) == 2
	})
	base := seq.Content
	// Replay at the original slots relative to items not managed by Configure.
	seq.Content = nil
	at := 0
	for _, it := range b.Items {
		i := min(it.Before, len(base))
		seq.Content = append(seq.Content, base[at:i]...)
		at = i
		if len(it.Order) != 0 && i < len(base) && nameOf(base[i]) == nameOf(&it.Patch) {
			mergePatch(base[i], &it.Patch, it.Order)
			seq.Content = append(seq.Content, base[i])
			at++
			continue
		}
		seq.Content = append(seq.Content, &it.Patch)
	}
	seq.Content = append(seq.Content, base[at:]...)
}

func mergePatch(dst, src *yaml.Node, order []string) {
	for i := 0; i+1 < len(src.Content); i += 2 {
		key := src.Content[i].Value
		if !departure(key) {
			continue
		}
		at := len(dst.Content)
		if j := slices.Index(order, key); j >= 0 {
			for _, k := range order[j+1:] {
				if p := slot(dst, k); p >= 0 {
					at = p
					break
				}
			}
		}
		dst.Content = slices.Insert(dst.Content, at, src.Content[i], src.Content[i+1])
	}
}

func (b *Back) touched(row string, current []*yaml.Node) Fields {
	var next []*yaml.Node
	for i := range b.Items {
		next = append(next, &b.Items[i].Patch)
	}
	byField := slices.Contains(b.Fields, row)
	oldFields, newFields := departures(current, row, byField), departures(next, row, byField)
	f := Fields{All: !slices.Equal(oldFields.config, newFields.config), Enabled: !slices.Equal(oldFields.enabled, newFields.enabled)}
	for k, v := range oldFields.set {
		if !slices.Equal(v, newFields.set[k]) {
			f.Names = append(f.Names, k)
		}
	}
	for k := range newFields.set {
		if _, ok := oldFields.set[k]; !ok {
			f.Names = append(f.Names, k)
		}
	}
	slices.Sort(f.Names)
	return f
}

type rowDepartures struct {
	config, enabled []string
	set             map[string][]string
}

func departures(items []*yaml.Node, row string, byField bool) rowDepartures {
	out := rowDepartures{set: make(map[string][]string)}
	for _, it := range items {
		if nameOf(it) != row {
			continue
		}
		n := member(it, "set")
		if cfg := member(it, "config"); cfg != nil {
			if byField && cfg.Kind == yaml.MappingNode {
				// A field form edits a pre-existing profile config in place. Only
				// its changed keys must be free of overrides when undoing it.
				out.config = append(out.config, "map")
				n = cfg
			} else {
				out.config = append(out.config, signature(cfg))
			}
		}
		if n := member(it, "enabled"); n != nil {
			out.enabled = append(out.enabled, signature(n))
		}
		if n != nil {
			for i := 0; i+1 < len(n.Content); i += 2 {
				k := n.Content[i].Value
				out.set[k] = append(out.set[k], strconv.Itoa(len(out.config))+":"+signature(n.Content[i+1]))
			}
		}
	}
	return out
}
