// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// The index commands and what they answer (added at 0.8; ADR-067 decisions 14 to 17; ADR-061
// decision 88). An index is trusted for discovery alone: each method that reads a document
// verifies its detached signature over the raw bytes first, and what an index lists is still
// verified by its own signature.

// Index is one entry of indexes of trust.yaml: its key by id, Release for the release key.
type Index struct {
	Name, URL, KeyID         string
	IDs, RequireAttestations []string
}

// MayList reports whether a pattern of x covers id.
func (x Index) MayList(id string) bool {
	owner, _, _ := strings.Cut(id, "/")
	return slices.Contains(x.IDs, id) || slices.Contains(x.IDs, owner+"/*")
}

// ErrNoIndex is the usage error of a request that an index answers where trust.yaml names none.
var ErrNoIndex = usage("trust.yaml names no index, and none is configured by default: aiopsctl index add adds one (ADR-067 decision 14)")

// IndexOf returns the index of xs, those of trust.yaml, that resolves id: the one called name, or
// with none the only one that may list id. Where two may, the request names one of them, whether
// or not both list the id now: an id that a private index does not list yet must never come from a
// public one (ADR-067 decision 14).
func IndexOf(xs []Index, id, name string) (Index, error) {
	if len(xs) == 0 {
		return Index{}, ErrNoIndex
	}
	if name != "" {
		i := slices.IndexFunc(xs, func(x Index) bool { return x.Name == name })
		if i < 0 {
			return Index{}, usage("trust.yaml names no index %s", name)
		}
		if id != "" && !xs[i].MayList(id) {
			return Index{}, refused("trust.yaml lets the index %s list %v, and not %s", name, xs[i].IDs, id)
		}
		return xs[i], nil
	}
	var may []Index
	var names []string
	for _, x := range xs {
		if x.MayList(id) {
			may, names = append(may, x), append(names, x.Name)
		}
	}
	switch len(may) {
	case 0:
		return Index{}, refused("no index of trust.yaml may list %s", id)
	case 1:
		return may[0], nil
	}
	return Index{}, usage("the indexes %s may each list %s: name one with --index, since none is looked in after another (ADR-067 decision 14)", strings.Join(names, " and "), id)
}

// IndexRequest is index add: the entry that it appends to indexes of trust.yaml. KeyFile is a
// public key file, or the word Release for the release key, beside which alone the patterns of
// the owners aiops and contrib are taken (ADR-067 decision 17).
type IndexRequest struct {
	Caller
	Home, Name, URL, KeyFile string
	IDs, RequireAttestations []string
}

// ComposeIndexRequest is index compose: the repository Dir of an index, composed into the
// document at the path Out. Previous is the document before it, a path or a URL beside which its
// signature is, and Key the public key file that verifies it, or the word Release; with none the
// serial is 1. An expired one is taken. Each release of Against gates the newest version of every
// plugin, and its outcome is written as compat. An artifact that Previous does not list as it is,
// is held to its entry: what its plugin.yaml says, the signature by a key of the publisher, and its
// attestations. With Check nothing is written, and Out may be "".
type ComposeIndexRequest struct {
	Caller
	Dir, Out, Previous, Key string
	Against                 []IndexRelease
	Check                   bool
}

// IndexRelease is a release of the platform, its version and the path of its published signed
// manifest, which does not state the version.
type IndexRelease struct{ Version, Manifest string }

// ComposedIndex is what index compose did: the document, the zero value where a finding refused
// it, the paths written, and every finding, whose Check names its rule and whose File is that of
// the entry. A warning refuses nothing.
type ComposedIndex struct {
	Written
	Index    IndexInfo
	Findings []launch.Diagnostic
}

// SignIndexRequest is index sign: the document at the path Document, signed with the private key
// file Key into a detached signature beside it, whose path Written names: that of the document and
// the suffix that a client adds to its URL (ADR-020 decision 48).
type SignIndexRequest struct {
	Caller
	Document, Key string
}

// VerifyIndexRequest is index verify: the document at a path or a URL, held to the public key
// file Key, or the word Release, as a client holds it. Name, where it is not "", is the name that
// it must state.
type VerifyIndexRequest struct {
	Caller
	Document, Key, Name string
}

// IndexInfo is what a document says of itself, and how many plugins it lists.
type IndexInfo struct {
	Name    string
	Serial  uint64
	Expires time.Time
	Plugins int
}

// SearchRequest is plugin search: Query, matched without case in the id, the title and each
// system of every plugin that the indexes of Home list and may list, "" for all. Index names the
// one index to search, "" for every one.
type SearchRequest struct {
	Caller
	Home, Index, Query string
}

// Found is one version of a plugin as the index Index lists it: what Search answers for the
// newest one that is not taken down, and Resolve for the one asked. RenamedTo is set where the
// entry of ID was renamed, and then a found entry may have no version; RenamedFrom is the id
// that was asked for where Resolve followed a rename.
type Found struct {
	Index          string   `json:"index"`
	ID             string   `json:"id"`
	RenamedFrom    string   `json:"renamedFrom,omitempty"`
	RenamedTo      string   `json:"renamedTo,omitempty"`
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	Version        string   `json:"version"`
	Spec           string   `json:"spec"` // the artifact by digest, as Install takes it
	ManifestDigest string   `json:"manifestDigest"`
	License        string   `json:"license"`
	Runtimes       []string `json:"runtimes"`
	Systems        []string `json:"systems"`
	Level          string   `json:"level,omitempty"` // the conformance level of a harness, replay or live
	Release        string   `json:"release"`         // the newest release that the index checked it against,
	Status         string   `json:"status"`          // and the outcome
}

// Matches reports whether the query of a search finds f: without case, in its id, its title or one
// of its systems.
func (f Found) Matches(query string) bool {
	return slices.ContainsFunc(append([]string{f.ID, f.Title}, f.Systems...), func(s string) bool {
		return strings.Contains(strings.ToLower(s), strings.ToLower(query))
	})
}

// IndexSpec reads a spec <id>@<version>, or <id> for the newest version that is not taken down,
// which an index resolves; ok is false for any other text.
func IndexSpec(spec string) (id, version string, ok bool) {
	id, version, at := strings.Cut(spec, "@")
	owner, name, _ := strings.Cut(id, "/")
	return id, version, kebab.MatchString(owner) && kebab.MatchString(name) && (!at || semantic.MatchString(version))
}

// OCISpec reports whether spec is oci:// with a reference to an artifact: a registry, a repository, and a tag, a
// digest or both, with no user, query or path of a host (added at 0.10).
func OCISpec(spec string) bool { return len(spec) <= 1024 && reference.MatchString(spec) }

var (
	reference     = regexp.MustCompile(`^oci://([A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?|\[[0-9A-Fa-f:.]+\])(:[0-9]{1,5})?(/[a-z0-9]+([._-]+[a-z0-9]+)*)+(:[A-Za-z0-9_][A-Za-z0-9._-]{0,127})?(@sha256:[0-9a-f]{64})?$`)
	semantic      = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
	predicateType = regexp.MustCompile(`^https://[A-Za-z0-9.-]+(:[0-9]+)?(/[A-Za-z0-9._~/?=%@+-]*)?$`)
)

// BundleName reports whether s may be the name of a bundle that a release ships: one word, which neither an id
// of an artifact nor a reference nor an absolute path is.
func BundleName(s string) bool { return kebab.MatchString(s) }

// PredicateType reports whether s is a predicate type as requireAttestations and a record state it.
func PredicateType(s string) bool { return len(s) <= 512 && predicateType.MatchString(s) }

// IndexURL reports whether s is where a document may be fetched from: https, or http on the
// loopback, with no user, query or fragment (ADR-067 decision 17).
func IndexURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Host != "" && u.Path != "" && u.User == nil && !u.ForceQuery && u.RawQuery == "" && !strings.Contains(s, "#") && Fetched(u)
}

// Fetched reports whether a client of an index follows u, that of a redirect too.
func Fetched(u *url.URL) bool {
	ip := net.ParseIP(u.Hostname())
	return u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || ip != nil && ip.IsLoopback())
}

// IndexForm refuses an entry of indexes that no reader of trust.yaml takes (ADR-067 decision
// 17), but for a name that is there already.
func IndexForm(r IndexRequest) error {
	if !kebab.MatchString(r.Name) {
		return refused("%q is not the name of an index, which is kebab-case", r.Name)
	}
	if !IndexURL(r.URL) {
		return refused("the url %q of an index is not https, or http on the loopback, with no user, query or fragment", r.URL)
	}
	if len(r.IDs) == 0 {
		return refused("an index states the id patterns that it may list")
	}
	for _, p := range r.IDs {
		owner, name, ok := strings.Cut(p, "/")
		if !ok || !kebab.MatchString(owner) || name != "*" && !kebab.MatchString(name) {
			return refused("%q is not an id pattern: <owner>/<name> or <owner>/*", p)
		}
		if (owner == "aiops" || owner == "contrib") && r.KeyFile != Release {
			return refused("only an index with the release key lists %s: the owner is reserved (ADR-048 decision 14)", p)
		}
	}
	if i := slices.IndexFunc(r.RequireAttestations, func(s string) bool { return !PredicateType(s) }); i >= 0 {
		return refused("%q is not a predicate type, an https URL", r.RequireAttestations[i])
	}
	return nil
}
