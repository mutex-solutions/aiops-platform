// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// RowSecretScope follows the same outermost group as the launcher stamps on a reference.
func RowSecretScope(row launch.Row, rows []launch.Row) string {
	outer := row
	for i := 0; outer.Parent != "" && i < len(rows); i++ {
		j := slices.IndexFunc(rows, func(r launch.Row) bool { return r.ID == outer.Parent })
		if j < 0 {
			break
		}
		outer = rows[j]
	}
	return cmp.Or(outer.Origin, row.Plugin)
}

// WantRow carries one composed row and metadata about where it may send its secrets.
type WantRow struct {
	Row     launch.Row
	Scope   string
	Schema  []byte
	Network []string
}

// HasSecretReference reports whether a row config wants any secret.
func HasSecretReference(config any) bool {
	found := false
	walkConfig(config, nil, nil, func(v any, _ configSchema, _ []string) bool {
		_, ok := SecretReference(v)
		found = found || ok
		return !found
	})
	return found
}

// WantsFor lists secret references by scope and name, bound to the rows and destinations now composed.
func WantsFor(rows []WantRow) []Want {
	type key struct{ scope, name string }
	type use struct{ rows, to map[string]bool }
	all := map[key]use{}
	for _, r := range rows {
		names := map[string]bool{}
		walkConfig(r.Row.Config, nil, nil, func(v any, _ configSchema, _ []string) bool {
			if name, ok := SecretReference(v); ok {
				names[name] = true
			}
			return true
		})
		if len(names) == 0 {
			continue
		}
		to := destinations(r)
		for name := range names {
			k := key{cmp.Or(r.Scope, r.Row.Plugin), name}
			u, found := all[k]
			if !found {
				u = use{map[string]bool{}, map[string]bool{}}
				all[k] = u
			}
			u.rows[r.Row.ID] = true
			maps.Copy(u.to, to)
		}
	}
	out := make([]Want, 0, len(all))
	for k, u := range all {
		w := Want{Scope: k.scope, Name: k.name, Rows: slices.Sorted(maps.Keys(u.rows)), To: slices.Sorted(maps.Keys(u.to))}
		if w.To == nil {
			w.To = []string{}
		}
		// Digest is empty during hashing and only the shown scope, name, rows and addresses take part.
		b, _ := json.Marshal(struct {
			Scope, Name string
			Rows, To    []string
		}{w.Scope, w.Name, w.Rows, w.To})
		d := sha256.Sum256(b)
		w.Digest = hex.EncodeToString(d[:])
		out = append(out, w)
	}
	slices.SortFunc(out, func(a, b Want) int { return cmp.Or(cmp.Compare(a.Scope, b.Scope), cmp.Compare(a.Name, b.Name)) })
	return out
}

func destinations(r WantRow) map[string]bool {
	out := map[string]bool{}
	add := func(v any, bare bool) {
		s, ok := v.(string)
		if !ok || strings.Contains(s, "${") {
			return
		}
		if u, err := url.Parse(s); err == nil && u.Scheme != "" && u.Hostname() != "" {
			u.User, u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = nil, "", false, "", ""
			out[u.String()] = true
		} else if bare && hostAddress(s) {
			out[s] = true
		}
	}
	s := schemaOf(r.Schema)
	collect := func(v any, s configSchema, bare bool) {
		walkConfig(v, s, nil, func(v any, s configSchema, _ []string) bool {
			if s.secret() {
				return false
			}
			add(v, bare)
			return true
		})
	}
	collect(r.Row.Config, s, false)
	for _, n := range r.Network {
		if p, isPointer := strings.CutPrefix(n, "config:"); isPointer {
			if v, sub, found := pointedConfig(r.Row.Config, s, p); found {
				collect(v, sub, true)
			}
		} else {
			add(n, true)
		}
	}
	return out
}

func pointedConfig(v any, s configSchema, pointer string) (any, configSchema, bool) {
	pointer, ok := strings.CutPrefix(pointer, "/")
	if !ok {
		return nil, nil, false
	}
	for _, k := range strings.Split(pointer, "/") {
		if s.secret() || strings.Count(k, "~") != strings.Count(k, "~0")+strings.Count(k, "~1") {
			return nil, nil, false
		}
		k = strings.ReplaceAll(strings.ReplaceAll(k, "~1", "/"), "~0", "~")
		switch x := v.(type) {
		case map[string]any:
			v, ok = x[k]
			s = s.sub(k)
			if !ok {
				return nil, nil, false
			}
		case []any:
			i, err := strconv.Atoi(k)
			if err != nil || i < 0 || i >= len(x) || strconv.Itoa(i) != k {
				return nil, nil, false
			}
			v, s = x[i], s.items()
		default:
			return nil, nil, false
		}
	}
	return v, s, !s.secret()
}

func hostAddress(s string) bool {
	if a, err := netip.ParseAddr(s); err == nil {
		return a.Zone() == ""
	}
	if h, p, err := net.SplitHostPort(s); err == nil {
		port, err := strconv.ParseUint(p, 10, 16)
		return err == nil && port != 0 && !strings.Contains(p, "+") && hostAddress(h)
	}
	s = strings.TrimSuffix(s, ".")
	if len(s) == 0 || len(s) > 253 {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' ||
			strings.Trim(label, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_") != "" {
			return false
		}
	}
	return true
}
