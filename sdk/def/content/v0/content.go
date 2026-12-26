// SPDX-License-Identifier: Apache-2.0

// Package content is the definition of the texts that ship beside the rows (00-decisions.md section
// 4.1; 07-c4-plugin-sdk.md section 7.1, "Bundle content"): the runbooks, personas and rule files of
// the bundles, what an installed pack brought, under its plugin id, and the runbooks that a tenant
// keeps in repositories of its own. All of it is data. Nothing here is a row, and no caller writes.
//
// # Names
//
// A file has one name, its owner and then its path: "aiops-datasources/runbooks/host.md" of a bundle,
// "acme/connector-x/runbooks/host.md" of the pack acme/connector-x, and "source:docs/runbooks/disk.md" of
// the source docs of the tenant. A file of a bundle may be named by its path alone, as the rows of the
// bundles do, while no other bundle has one of that path. A file of a source is also found by the
// address of its page, such as the one in the annotation runbook_url of an alert.
//
// # Runbooks
//
// A runbook is a file that ends in ".md", under runbooks/ of a bundle or a pack, or in a source. Its
// title is its first heading. It says which alerts it is for in front matter, by canonical labels:
//
//	---
//	match: {rule_pack: host-basics, signal_type: [saturation, errors]}
//	---
//	# What to read when a disk fills
//
// One alert has to have one of the values of each label. A runbook with no match is for no alert and
// is found by its name.
package content

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the content key, class -: open provider and consumer (00-decisions.md section 4.1).
var Key = kernel.NewKey[Content]("content", 0)

// The refusals, beside tenants.ErrNoTenant for a call with no handle. The text of each names no
// credential.
var (
	// ErrNotFound reports a name that no file has, or a path alone that two bundles have.
	ErrNotFound = errors.New("content: there is no such file")
	// ErrOutside refuses an address that is in no source of the tenant. Nothing is dialled for it.
	ErrOutside = errors.New("content: the address is in no source of the tenant")
	// ErrUnavailable reports a file of a source that cannot be read now, or of a pack whose files are
	// not those that install verified.
	ErrUnavailable = errors.New("content: the file cannot be read now")
)

// SourcePrefix begins the name of a file of a source.
const SourcePrefix = "source:"

// Content is what Key serves, for the tenant of the handle in ctx: with none a call returns
// tenants.ErrNoTenant, and kernel.ErrInactive once the provider is released. The bundles and the packs
// are those of the composition that runs, the same for every tenant, and the sources those of the
// tenant alone.
type Content interface {
	// Read returns the file with the name, or at the address of its page.
	Read(ctx context.Context, name string) (*File, error)
	// Runbooks returns those that are for one of the alerts, each given by its labels: first those that
	// match more labels, then by name. With no alert it returns every runbook, by name.
	Runbooks(ctx context.Context, alerts []map[string]string) (*Runbooks, error)
}

// File is one file as its owner wrote it. Who gets it owns its bytes.
type File struct {
	Name string // the whole one, with the owner
	Data []byte
	// Revision says which text it is: the commit of a source that tells it, and else a digest.
	Revision string
	// Link is the page of a file of a source, for a person, "" for none.
	Link string
}

// Runbook is what is known of a runbook without its text.
type Runbook struct {
	Name  string
	Title string // one line
	Match map[string][]string
	Link  string
}

// Runbooks is an answer of Content.Runbooks.
type Runbooks struct {
	List []Runbook
	// Missing says in one line each what could not be read, so that a reader does not take an answer
	// for all there is.
	Missing []string
}

// IsRunbook reports whether the whole name is that of a runbook.
func IsRunbook(name string) bool {
	of, sourced := strings.CutPrefix(name, SourcePrefix)
	return strings.HasSuffix(of, ".md") && (sourced || strings.Contains(of, "/runbooks/"))
}

// For reports whether b is for one of the alerts.
func (b Runbook) For(alerts []map[string]string) bool {
	return len(b.Match) > 0 && slices.ContainsFunc(alerts, func(has map[string]string) bool {
		for label, values := range b.Match {
			if has[label] == "" || !slices.Contains(values, has[label]) {
				return false
			}
		}
		return true
	})
}

// Choose is the rule of Content.Runbooks for every provider.
func Choose(all []Runbook, alerts []map[string]string) []Runbook {
	out := slices.Clone(all)
	if len(alerts) > 0 {
		out = slices.DeleteFunc(out, func(b Runbook) bool { return !b.For(alerts) })
	}
	slices.SortFunc(out, func(a, b Runbook) int {
		if n := len(b.Match) - len(a.Match); n != 0 && len(alerts) > 0 {
			return n
		}
		if a.Name < b.Name {
			return -1
		}
		return 1
	})
	return out
}
