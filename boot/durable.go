package boot

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// The derived durable names of ADR-064 decisions 23 and 26 and the clauses of gate
// checks 1 and 7 that read an in-process durable entry (ADR-048 addition of
// 2026-12-19). boot imports neither sdk/def/sql, sdk/def/durable nor the SQL driver: names are
// computed here from the plugin id and entries are read as plain data.

func durableKebabRE() *regexp.Regexp {
	return regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
}
func durablePrefixRE() *regexp.Regexp { return regexp.MustCompile(`^[a-z][a-z0-9]*_$`) }
func durableNameRE2() *regexp.Regexp  { return regexp.MustCompile(`^[a-z_][a-z0-9_]*$`) }

// DurableName derives the schema name and the name part of a plugin's roles from its
// id: for the owner aiops the name with '-' written '_'; for any other owner the owner
// and the name, each so written, joined by "__"; a name longer than 44 bytes is cut to
// its first 33 bytes and gets '_' and the first ten hexadecimal digits of the SHA-256
// of the plugin id.
func DurableName(pluginID string) (string, error) {
	owner, name, ok := strings.Cut(pluginID, "/")
	if !ok || strings.Contains(name, "/") || len(owner) > 128 || len(name) > 128 ||
		!durableKebabRE().MatchString(owner) || !durableKebabRE().MatchString(name) {
		return "", fmt.Errorf("plugin id %q is not <owner>/<name> in kebab-case", pluginID)
	}
	o, n := strings.ReplaceAll(owner, "-", "_"), strings.ReplaceAll(name, "-", "_")
	base := n
	if owner != "aiops" {
		base = o + "__" + n
	}
	if len(base) > 44 {
		sum := sha256.Sum256([]byte(pluginID))
		base = base[:33] + "_" + hex.EncodeToString(sum[:])[:10]
	}
	return base, nil
}

// DurableRoleName builds prefix + kind + "_" + name for the role kinds p, m, w and s,
// checking the prefix bound of 15 bytes, the name bound of 44 bytes and the whole name
// of at most 63 bytes (ADR-064 decision 23).
func DurableRoleName(prefix string, kind byte, name string) (string, error) {
	if len(prefix) < 2 || len(prefix) > 15 || !durablePrefixRE().MatchString(prefix) {
		return "", fmt.Errorf("role prefix %q must be [a-z][a-z0-9]*_ of at most 15 bytes", prefix)
	}
	if kind != 'p' && kind != 'm' && kind != 'w' && kind != 's' {
		return "", fmt.Errorf("role kind %q is not one of p, m, w and s", string(rune(kind)))
	}
	if len(name) == 0 || len(name) > 44 || !durableNameRE2().MatchString(name) {
		return "", fmt.Errorf("role name %q is not a lowercase SQL identifier of at most 44 bytes", name)
	}
	r := prefix + string(kind) + "_" + name
	return r, nil
}

// DefinitionOwnedNamespace returns the name that a definition fixes for the namespace it
// owns, by its key (ADR-064 decisions 12 and 26): the outbox of events, and the chains of audit
// (ADR-066 decision 18). boot imports neither definition: a test holds the names to them.
func DefinitionOwnedNamespace(key string) (string, bool) {
	switch key {
	case "events":
		return "events_outbox", true
	case "audit":
		return "audit_chain", true
	}
	return "", false
}

// durableSchema is one schema entry of durable as the gate reads it.
type durableSchema struct {
	version        int64
	migrator       bool
	migrations     []durableMigration
	catalog        string
	platformTables []string
}

type durableMigration struct {
	kind    string
	version int64
}

type durableEntry struct {
	kind    string
	key     string
	name    string
	version int64  // of a definitionOwned entry
	digest  string // of a definitionOwned entry
}

// durableEntries reads the plain data of a manifest's durable list into the schema
// entry and the other entries. The manifest reader has already checked the shape.
func durableEntries(raw []any) (schema *durableSchema, entries []durableEntry) {
	for _, v := range raw {
		e, ok := v.(map[string]any)
		if !ok {
			continue
		}
		kind, _ := e["kind"].(string)
		switch kind {
		case "schema":
			if schema != nil {
				continue
			}
			s := &durableSchema{}
			if n, ok := e["version"].(int64); ok {
				s.version = n
			}
			s.migrator, _ = e["migrator"].(bool)
			s.catalog, _ = e["catalog"].(string)
			if ms, ok := e["migrations"].([]any); ok {
				for _, m := range ms {
					mm, _ := m.(map[string]any)
					mk, _ := mm["kind"].(string)
					v, _ := mm["version"].(int64)
					s.migrations = append(s.migrations, durableMigration{mk, v})
				}
			}
			if ts, ok := e["platformTables"].([]any); ok {
				for _, t := range ts {
					if str, ok := t.(string); ok {
						s.platformTables = append(s.platformTables, str)
					}
				}
			}
			schema = s
		case "jobKind":
			name, _ := e["name"].(string)
			entries = append(entries, durableEntry{kind: kind, name: name})
		case "sidecar", "external":
			name, _ := e["name"].(string)
			entries = append(entries, durableEntry{kind: kind, name: name})
		case "definitionOwned":
			own := durableEntry{kind: kind}
			own.key, _ = e["key"].(string)
			own.name, _ = e["name"].(string)
			own.version, _ = e["version"].(int64)
			own.digest, _ = e["digest"].(string)
			entries = append(entries, own)
		default:
			entries = append(entries, durableEntry{kind: kind})
		}
	}
	return schema, entries
}

// durableHasUse reports whether the manifest's uses holds key.
func durableHasUse(m Manifest, key string) bool {
	return slices.ContainsFunc(m.Uses, func(u ManifestUse) bool { return u.Key == key })
}

// durableHasProvide reports whether the manifest's provides holds key.
func durableHasProvide(m Manifest, key string) bool {
	return slices.ContainsFunc(m.Provides, func(k ManifestKey) bool { return k.Key == key })
}

// durableCatalogDigest reads the digest of a module's declared catalog, an opaque value
// whose only agreed door is Digest() (string, error), as sdk/def/sql.Catalog has. A
// plain digest string is accepted too.
func durableCatalogDigest(catalog any) (string, bool, error) {
	switch c := catalog.(type) {
	case nil:
		return "", false, nil
	case string:
		return c, true, nil
	case interface{ Digest() (string, error) }:
		d, err := c.Digest()
		return d, true, err
	default:
		return "", false, nil
	}
}
