// SPDX-License-Identifier: Apache-2.0

package durable

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Namespace is the data of a definition-owned namespace: the name and the SQL that the
// definition fixes (ADR-064 decisions 12 and 26). The definition exports it, a provider
// refers to it in DefinitionOwned, and the durable leader creates it.
type Namespace struct {
	Key            kernel.AnyKey     `json:"-"` // the definition's key, which the digest leaves out
	Name           string            // the schema, and the name part of the writer role
	Version        int               // the number of Steps
	Steps          []NamespaceStep   // contiguous from 1, expand only at S3
	WriterRights   map[string]string // by table, what the functions need: "SELECT, INSERT"
	PlatformTables []string          // those with no tenant_id, which get no policy
	Caller         ProviderRights    // the plugin role of a provider
	Maintain       ProviderRights    // the maintenance role of a provider
}

// NamespaceStep is one version of a namespace. Tables runs as the migration owner;
// Functions runs as the writer role and holds CREATE OR REPLACE FUNCTION alone.
type NamespaceStep struct{ Tables, Functions string }

// ProviderRights is what one role of a provider may do in a namespace: the functions it
// executes, each as "emit(text,text,bytea)", and by table its rights, as "SELECT".
type ProviderRights struct {
	Execute []string
	Tables  map[string]string
}

var (
	functionRE = regexp.MustCompile(`^[a-z_][a-z0-9_]*\(([a-z][a-z0-9_ ]*(\[\])?(,[a-z][a-z0-9_ ]*(\[\])?)*)?\)$`)
	rightsRE   = regexp.MustCompile(`^(SELECT|INSERT|UPDATE|DELETE)(, (SELECT|INSERT|UPDATE|DELETE))*$`)
)

// Validate checks the names, the steps and the rights. The name is at most 44 bytes, so
// that the name of its writer role is an identifier (ADR-064 decision 23).
func (n Namespace) Validate() error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: namespace %q: %s", ErrSpec, n.Name, fmt.Sprintf(format, a...))
	}
	if n.Key == nil || n.Key.Name() == "" {
		return bad("no definition key")
	}
	if !validIdent(n.Name) || len(n.Name) > 44 {
		return bad("the name is not a lowercase SQL identifier of at most 44 bytes")
	}
	if n.Version < 1 || n.Version != len(n.Steps) {
		return bad("version %d needs as many steps, got %d", n.Version, len(n.Steps))
	}
	for i, s := range n.Steps {
		if s.Tables == "" || s.Functions == "" {
			return bad("step %d holds an empty file", i+1)
		}
	}
	if i := slices.IndexFunc(n.PlatformTables, func(t string) bool { return !validIdent(t) }); i >= 0 {
		return bad("platform table %q", n.PlatformTables[i])
	}
	for who, r := range map[string]ProviderRights{"writer": {Tables: n.WriterRights}, "caller": n.Caller, "maintenance": n.Maintain} {
		for t, rights := range r.Tables {
			if !validIdent(t) || !rightsRE.MatchString(rights) {
				return bad("%s rights %q on table %q", who, rights, t)
			}
		}
		for _, f := range r.Execute {
			if !functionRE.MatchString(f) {
				return bad("%s function %q is not name(type,...)", who, f)
			}
		}
	}
	return nil
}

// Digest is the SHA-256 over the JSON of every field but Key, in hexadecimal. The
// manifest entry carries it, so that the leader refuses a provider that was built
// against another version of the definition.
func (n Namespace) Digest() (string, error) {
	b, err := json.Marshal(n)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}
