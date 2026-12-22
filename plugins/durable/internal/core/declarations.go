// SPDX-License-Identifier: Apache-2.0

package core

import (
	"errors"
	"fmt"
	"regexp"
	"slices"

	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
)

// Declaration errors (ADR-064 decisions 26 and 27).
var (
	ErrDeclaration       = errors.New("durable: invalid declaration")
	ErrContractMigration = errors.New("durable: contract migration refused at S3")
	ErrUnsupported       = errors.New("durable: declaration waits for a later step")
	ErrKindNotProvided   = errors.New("durable: kind is not provided by the registrant")
)

// SchemaDecl is one validated schema entry of Spec.Durable.
type SchemaDecl struct {
	Version        int
	Migrations     []sd.Migration
	CatalogDigest  string
	PlatformTables []string
	Migrator       bool
}

// JobKindDecl is one validated job-kind entry.
type JobKindDecl struct {
	Name  string
	Class sd.QueueClass
}

// Declaration is the validated durable declaration of one module. SchemaName and
// RoleName are derived from PluginID.
type Declaration struct {
	PluginID        string
	Origin          string
	Scope           string
	SchemaName      string
	RoleName        string
	Schema          *SchemaDecl
	KV              bool
	Blob            bool
	Secrets         bool
	JobKinds        []JobKindDecl
	DefinitionOwned []string // the keys of the definitions
}

func identRE() *regexp.Regexp  { return regexp.MustCompile(`^[a-z_][a-z0-9_]*$`) }
func nameRE() *regexp.Regexp   { return regexp.MustCompile(`^[a-z][a-z0-9_-]*$`) }
func digestRE() *regexp.Regexp { return regexp.MustCompile(`^[0-9a-f]{64}$`) }

func validIdent(s string) bool { return len(s) > 0 && len(s) <= 63 && identRE().MatchString(s) }
func validName(s string) bool  { return len(s) > 0 && len(s) <= 63 && nameRE().MatchString(s) }

// ParseDeclarations validates entries, the manifest's durable list of one module,
// and derives the schema and role names of pluginID (ADR-064 decisions 26 and 27).
// A contract migration and a sidecar or external entry are refused.
func ParseDeclarations(pluginID, origin, scope, rolePrefix string, entries []any) (*Declaration, error) {
	schemaName, err := driver.DerivedName(pluginID)
	if err != nil {
		return nil, err
	}
	roleName, err := driver.PluginRole(rolePrefix, pluginID)
	if err != nil {
		return nil, err
	}
	if scope == "" {
		scope = pluginID
	}
	d := &Declaration{PluginID: pluginID, Origin: origin, Scope: scope, SchemaName: schemaName, RoleName: roleName}
	for i, raw := range entries {
		e, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%w: entry %d is not a mapping", ErrDeclaration, i)
		}
		kind, _ := e["kind"].(string)
		switch kind {
		case "schema":
			if d.Schema != nil {
				return nil, fmt.Errorf("%w: schema is declared twice", ErrDeclaration)
			}
			sc, err := parseSchema(e)
			if err != nil {
				return nil, err
			}
			d.Schema = sc
		case "kv":
			d.KV = true
		case "blob":
			d.Blob = true
		case "secretScope":
			d.Secrets = true
		case "jobKind":
			name, _ := e["name"].(string)
			class, _ := e["class"].(string)
			if !validName(name) {
				return nil, fmt.Errorf("%w: jobKind name %q is invalid", ErrDeclaration, name)
			}
			jk := sd.JobKind{Name: name, Class: sd.QueueClass(class)}
			if !slices.Contains([]sd.QueueClass{sd.QueueIngest, sd.QueueNotify, sd.QueueInvestigate, sd.QueueRemediate,
				sd.QueueReconcile, sd.QueueCompliance, sd.QueueDeliver, sd.QueueReport}, jk.Class) {
				return nil, fmt.Errorf("%w: jobKind %q has unknown class %q", ErrDeclaration, name, class)
			}
			for _, existing := range d.JobKinds {
				if existing.Name == name {
					return nil, fmt.Errorf("%w: jobKind %q is repeated", ErrDeclaration, name)
				}
			}
			d.JobKinds = append(d.JobKinds, JobKindDecl{Name: name, Class: jk.Class})
		case "sidecar", "external":
			return nil, fmt.Errorf("%w: %s entry %v awaits its later step", ErrUnsupported, kind, e["name"])
		case "definitionOwned":
			key, err := parseOwned(e)
			if err != nil {
				return nil, err
			}
			d.DefinitionOwned = append(d.DefinitionOwned, key)
		default:
			return nil, fmt.Errorf("%w: unknown durable entry kind %q", ErrDeclaration, kind)
		}
	}
	return d, nil
}

func parseSchema(e map[string]any) (*SchemaDecl, error) {
	version, ok := asInt(e["version"])
	if !ok || version < 1 {
		return nil, fmt.Errorf("%w: schema version is not positive", ErrDeclaration)
	}
	digest, _ := e["catalog"].(string)
	if !digestRE().MatchString(digest) {
		return nil, fmt.Errorf("%w: schema catalog %q is not a 64-digit lowercase hex digest", ErrDeclaration, digest)
	}
	migrator, _ := e["migrator"].(bool)
	rawMigrations, ok := e["migrations"].([]any)
	if !ok || len(rawMigrations) != version {
		return nil, fmt.Errorf("%w: schema version %d needs %d migrations", ErrDeclaration, version, version)
	}
	ms := make([]sd.Migration, 0, len(rawMigrations))
	for i, raw := range rawMigrations {
		m, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%w: migration %d is not a mapping", ErrDeclaration, i+1)
		}
		v, vok := asInt(m["version"])
		if !vok || v != i+1 {
			return nil, fmt.Errorf("%w: migration %d has version %v; versions are contiguous from 1", ErrDeclaration, i+1, m["version"])
		}
		mk, _ := m["kind"].(string)
		if mk == string(sd.MigrationContract) {
			return nil, fmt.Errorf("%w: migration %d is contract; a contract migration waits for a bake period", ErrContractMigration, v)
		}
		if mk != string(sd.MigrationExpand) {
			return nil, fmt.Errorf("%w: migration %d has mark %q", ErrDeclaration, v, mk)
		}
		ms = append(ms, sd.Migration{Version: v, Kind: sd.MigrationExpand})
	}
	tablesRaw, ok := e["platformTables"].([]any)
	if !ok {
		return nil, fmt.Errorf("%w: schema platformTables is not a list", ErrDeclaration)
	}
	tables := make([]string, 0, len(tablesRaw))
	last := ""
	for _, raw := range tablesRaw {
		t, ok := raw.(string)
		if !ok || !validIdent(t) {
			return nil, fmt.Errorf("%w: platform table %v is not a lowercase SQL identifier", ErrDeclaration, raw)
		}
		if t <= last {
			return nil, fmt.Errorf("%w: platform tables are a sorted set", ErrDeclaration)
		}
		last = t
		tables = append(tables, t)
	}
	return &SchemaDecl{Version: version, Migrations: ms, CatalogDigest: digest, PlatformTables: tables, Migrator: migrator}, nil
}

func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case int32:
		return int(n), true
	default:
		return 0, false
	}
}

// keyOfKind is the definition key name whose provider may declare a namespace kind
// (ADR-064 decision 9).
func keyOfKind(kind sd.Kind) (string, bool) {
	switch kind {
	case sd.KindKV:
		return "kv", true
	case sd.KindBlob:
		return "blob", true
	case sd.KindJobs:
		return "jobs", true
	case sd.KindEvents:
		return "events", true
	case sd.KindSecrets:
		return "secrets", true
	case sd.KindSidecars:
		return "sidecars", true
	case sd.KindExternal:
		return "external", true
	default:
		return "", false
	}
}

// KeyOfKind exposes the kind key name to the plugin package through its alias.
func KeyOfKind(kind sd.Kind) (string, bool) { return keyOfKind(kind) }
