// SPDX-License-Identifier: Apache-2.0

// Package index is the plugin index in format 1.0 (ADR-048 decision 20; ADR-067 decisions
// 13 to 16; 07-c4-plugin-sdk.md, "Index"): the document that a client reads, its
// composition from a repository with one file per plugin, and the lint of an entry. It
// opens no connection, verifies no signature and reads no home: Read takes bytes whose
// detached signature its caller verified, and the index is trusted for discovery alone,
// since install verifies each artifact by its own signature.
package index

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

// Version is indexVersion, frozen-additive: within major 1 a minor adds a field and
// changes nothing else, so a reader ignores the unknown fields of a higher minor.
const Version = "1.0"

// Document is the composed index. Plugins is sorted by id.
type Document struct {
	IndexVersion string `json:"indexVersion"`
	// Name is the name of the index, which trust.yaml of a site gives it too.
	Name string `json:"name"`
	// Serial grows with each composition; a client refuses a lower one than it has seen.
	Serial uint64 `json:"serial"`
	// Expires is the instant from which no client uses the document.
	Expires time.Time `json:"expires"`
	Plugins []Plugin  `json:"plugins"`
}

// Plugin is one entry: a file plugins/<owner>/<name>.yaml of the repository, and one
// member of plugins in the document. Title, Description, Source and Support are those of
// plugin.yaml of the newest version. RenamedTo names the id that took the place of this one.
type Plugin struct {
	ID          string    `json:"id"`
	Publisher   Publisher `json:"publisher"`
	Title       string    `json:"title,omitempty"`
	Description string    `json:"description,omitempty"`
	Source      string    `json:"source,omitempty"`
	Support     *Support  `json:"support,omitempty"`
	RenamedTo   string    `json:"renamedTo,omitempty"`
	Versions    []Release `json:"versions"` // newest first
}

// Publisher is who publishes the plugin: ID equals the owner of the plugin id, and Keys
// are the PEM public keys against which the checks of a pull request hold a signature.
type Publisher struct {
	ID   string   `json:"id"`
	Name string   `json:"name,omitempty"`
	URL  string   `json:"url,omitempty"`
	Keys []string `json:"keys"`
}

// Support is where a user of the plugin asks for help: at least one of the two.
type Support struct {
	URL   string `json:"url,omitempty"`
	Email string `json:"email,omitempty"`
}

// Release is one version of a plugin. Artifact names its OCI manifest by digest, and
// ManifestDigest is that of its plugin.yaml, whose requires is Requires.
type Release struct {
	Version        string          `json:"version"`
	Artifact       string          `json:"artifact"` // oci://<registry>/<repo>@sha256:<hex>
	ManifestDigest string          `json:"manifestDigest"`
	Runtimes       []string        `json:"runtimes"`
	License        string          `json:"license"`
	Requires       json.RawMessage `json:"requires"`
	Integrates     []Integration   `json:"integrates,omitempty"`
	Attestations   []Attestation   `json:"attestations"`
	// Yanked is why the version was taken down, "" for one that was not.
	Yanked string   `json:"yanked,omitempty"`
	Compat []Compat `json:"compat"` // newest release first
	// Content lists the content paths that the artifact carries, for the lint: whoever
	// reads the artifact sets it, and neither an entry nor a document states it.
	Content []string `json:"-"`
	// ToolText lists the files of the artifact that record what an MCP server says of its tools,
	// for the lint and set as Content is.
	ToolText []string `json:"-"`
}

// Integration is an entry of integrates of the manifest.
type Integration struct {
	System     string   `json:"system"`
	Versions   string   `json:"versions"`
	Tested     []string `json:"tested"`
	Credential string   `json:"credential"`
	License    string   `json:"license,omitempty"`
}

// Attestation is one statement that the artifact carries: its predicate type, the digest
// of its bundle and, for a harness, the conformance level, replay or live.
type Attestation struct {
	Type   string `json:"type"`
	Digest string `json:"digest"`
	Level  string `json:"level,omitempty"`
}

// Compat is what the checks of one release of the platform found of the version. Suite is
// the revision of each suite that ran, by definition, and Scenario <name>@<version> of the
// scenario that a pack ran.
type Compat struct {
	Release  string         `json:"release"`
	Status   string         `json:"status"`
	Suite    map[string]int `json:"suite,omitempty"`
	Scenario string         `json:"scenario,omitempty"`
	Checked  time.Time      `json:"checked"`
}

// The values of Compat.Status, a closed set of the major. No other word is a status.
const (
	SuitePassed  = "suite-passed"
	GatePassed   = "gate-passed"
	Incompatible = "incompatible"
	Failed       = "failed"
)

// What Read and Resolve refuse.
var (
	ErrVersion   = errors.New("index: indexVersion is not a version that this reader knows, 1.<minor>")
	ErrFormat    = errors.New("index: the document breaks format 1.0")
	ErrOther     = errors.New("index: the document is that of another index")
	ErrSerial    = errors.New("index: the serial is lower than one seen before")
	ErrExpired   = errors.New("index: the document has expired")
	ErrNotListed = errors.New("index: not listed")
	ErrYanked    = errors.New("index: the version was taken down")
)

// Read reads the document of the index that trust.yaml names name. verified are the bytes that
// a detached signature verified over with the key of the index: a caller that did not verify
// them does not call Read. One key may sign several indexes, so a document of another name is
// refused, and before its serial is judged: a server that hands one out would else replace
// this index, and freeze it. At 1.0 the bytes are the form that Bytes gives, so no other
// reader of them reads another content. A document whose serial is below seen, the highest
// that the client has seen of this index, or that has expired at now, is refused. A composer, which only continues the serial of
// the document before its own, passes the zero now, before which no document expires.
func Read(verified []byte, name string, now time.Time, seen uint64) (*Document, error) {
	var head struct {
		IndexVersion string `json:"indexVersion"`
	}
	if err := json.Unmarshal(verified, &head); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFormat, err)
	}
	major, minor, _ := strings.Cut(head.IndexVersion, ".")
	n, err := strconv.ParseUint(minor, 10, 16)
	if major != "1" || err != nil || strconv.FormatUint(n, 10) != minor {
		return nil, fmt.Errorf("%w: %q", ErrVersion, head.IndexVersion)
	}
	dec := json.NewDecoder(bytes.NewReader(verified))
	if n == 0 {
		dec.DisallowUnknownFields()
	}
	var d Document
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFormat, err)
	}
	if why := d.fault(); why != "" {
		return nil, fmt.Errorf("%w: %s", ErrFormat, why)
	}
	if form, err := d.Bytes(); n == 0 && (err != nil || !bytes.Equal(form, verified)) {
		return nil, fmt.Errorf("%w: at 1.0 a document is written in one form, with sorted keys, each once, and this one is not", ErrFormat)
	}
	switch {
	case d.Name != name:
		return nil, fmt.Errorf("%w: %s, not %s", ErrOther, d.Name, name)
	case d.Serial < seen:
		return nil, fmt.Errorf("%w: %s is at %d, and this client has seen %d", ErrSerial, d.Name, d.Serial, seen)
	case !now.Before(d.Expires):
		return nil, fmt.Errorf("%w: %s, at %s", ErrExpired, d.Name, d.Expires.Format(time.RFC3339))
	}
	return &d, nil
}

// Bytes returns d as it is signed and served: JSON with every object's keys sorted, two
// spaces of indent and a line feed at the end, so one content has one form.
func (d *Document) Bytes() ([]byte, error) {
	raw, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err = enc.Encode(v)
	return out.Bytes(), err
}

// Resolved is a version that Resolve found. ID is the id that the artifact has, and
// RenamedFrom the id that was asked for where the index follows a rename.
type Resolved struct {
	ID, RenamedFrom string
	Release
}

// Resolve finds a version of id, or with version "" the newest that is not taken down. An
// entry with renamedTo answers a version that it still lists itself; for every other
// request the one that it names answers, once, and RenamedFrom says so.
func (d *Document) Resolve(id, version string) (Resolved, error) {
	out := Resolved{ID: id}
	p, ok := d.plugin(id)
	if !ok {
		return Resolved{}, fmt.Errorf("%w: the index %s lists no %s", ErrNotListed, d.Name, id)
	}
	if p.RenamedTo != "" && (version == "" || p.release(version) == nil) {
		q, ok := d.plugin(p.RenamedTo)
		if !ok || q.RenamedTo != "" {
			return Resolved{}, fmt.Errorf("%w: %s was renamed to %s, which the index %s does not list under that id", ErrNotListed, id, p.RenamedTo, d.Name)
		}
		p, out = q, Resolved{ID: q.ID, RenamedFrom: id}
	}
	r := p.release(version)
	switch {
	case r == nil && version == "":
		err := fmt.Errorf("%w: the index %s lists no version of %s that was not taken down", ErrNotListed, d.Name, p.ID)
		if len(p.Versions) != 0 {
			out.Release = p.Versions[0]
			return out, allTaken{err}
		}
		return Resolved{}, err
	case r == nil:
		return Resolved{}, fmt.Errorf("%w: the index %s lists no %s@%s", ErrNotListed, d.Name, p.ID, version)
	case r.Yanked != "":
		out.Release = *r // review still needs the artifact identity of a refused version
		return out, fmt.Errorf("%w: %s@%s: %s", ErrYanked, p.ID, version, r.Yanked)
	}
	out.Release = *r
	return out, nil
}

type allTaken struct{ error }

func (e allTaken) Unwrap() []error { return []error{ErrYanked, e.error} }

func (d *Document) plugin(id string) (Plugin, bool) {
	i, ok := slices.BinarySearchFunc(d.Plugins, id, func(p Plugin, id string) int { return strings.Compare(p.ID, id) })
	if !ok {
		return Plugin{}, false
	}
	return d.Plugins[i], true
}

// release returns the release of version, or for "" the newest that was not taken down.
func (p Plugin) release(version string) *Release {
	for i, r := range p.Versions {
		if r.Version == version || version == "" && r.Yanked == "" {
			return &p.Versions[i]
		}
	}
	return nil
}

// fault is the first breach of the format in d, "" for none.
func (d *Document) fault() string {
	switch {
	case !kebab(d.Name):
		return fmt.Sprintf("name %q is not kebab-case", d.Name)
	case d.Serial == 0:
		return "serial is not 1 or more"
	case d.Expires.IsZero():
		return "the document states no expires"
	}
	for i, p := range d.Plugins {
		if i > 0 && d.Plugins[i-1].ID >= p.ID {
			return fmt.Sprintf("plugins is sorted by id, each once, and %s follows %s", p.ID, d.Plugins[i-1].ID)
		}
		if fs := p.faults(d.IndexVersion == Version); len(fs) > 0 {
			return fmt.Sprintf("%s: %s", p.ID, fs[0].Text)
		}
	}
	return ""
}

func digest(s string) bool { return regexp.MustCompile(`^sha256:[0-9a-f]{64}$`).MatchString(s) }

func artifact(s string) bool {
	return regexp.MustCompile(`^oci://[^\s/@]+/[^\s@]+@sha256:[0-9a-f]{64}$`).MatchString(s)
}

func kebab(s string) bool {
	return len(s) <= 128 && regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`).MatchString(s)
}

// pluginID reports whether s is a plugin id, <owner>/<name> (ADR-048 decision 29).
func pluginID(s string) bool {
	owner, name, ok := strings.Cut(s, "/")
	return ok && kebab(owner) && kebab(name)
}

// version reports whether s is a semantic version, whole and with no leading v.
func version(s string) bool {
	v := "v" + s
	return semver.IsValid(v) && semver.Canonical(v)+semver.Build(v) == v
}

// faults are the breaches of the format in one entry, which Read refuses in a document and
// the lint in a file: each names the field. strict refuses a field of requires that 1.0 has
// not, which a higher minor may.
func (p Plugin) faults(strict bool) []Finding {
	var out []Finding
	f := func(rule, format string, a ...any) {
		out = append(out, Finding{Rule: rule, Text: fmt.Sprintf(format, a...)})
	}
	owner, _, _ := strings.Cut(p.ID, "/")
	if !pluginID(p.ID) {
		f(RuleSchema, "id %q is not <owner>/<name> in kebab-case", p.ID)
	}
	if p.Publisher.ID != owner {
		f(RuleSchema, "publisher.id %q is not the owner of the id", p.Publisher.ID)
	}
	if len(p.Publisher.Keys) == 0 {
		f(RuleSchema, "publisher.keys names no key")
	}
	for _, k := range p.Publisher.Keys {
		if !publicKey(k) {
			f(RuleSchema, "publisher.keys holds what is not one PEM block PUBLIC KEY of an ECDSA P-256 key")
		}
	}
	if p.Support != nil && p.Support.URL == "" && p.Support.Email == "" {
		f(RuleSchema, "support names neither url nor email")
	}
	if p.RenamedTo != "" && (!pluginID(p.RenamedTo) || p.RenamedTo == p.ID) {
		f(RuleSchema, "renamedTo %q is not another plugin id", p.RenamedTo)
	}
	if len(p.Versions) == 0 && p.RenamedTo == "" {
		f(RuleSchema, "the entry lists no version")
	}
	for i, r := range p.Versions {
		if !version(r.Version) {
			f(RuleSchema, "version %q is not a semantic version", r.Version)
			continue
		}
		if i > 0 && semver.Compare("v"+p.Versions[i-1].Version, "v"+r.Version) <= 0 {
			f(RuleSchema, "versions is sorted, the newest first and each once, and %s follows %s", r.Version, p.Versions[i-1].Version)
		}
		for _, x := range r.faults(strict) {
			f(x.Rule, "%s: %s", r.Version, x.Text)
		}
	}
	return out
}

func (r Release) faults(strict bool) []Finding {
	var out []Finding
	f := func(rule, format string, a ...any) {
		out = append(out, Finding{Rule: rule, Text: fmt.Sprintf(format, a...)})
	}
	if !artifact(r.Artifact) {
		f(RuleDigest, "artifact %q is not oci://<registry>/<repository>@sha256:<hex>", r.Artifact)
	}
	if !digest(r.ManifestDigest) {
		f(RuleSchema, "manifestDigest %q is not sha256:<hex>", r.ManifestDigest)
	}
	for i, rt := range r.Runtimes {
		if !slices.Contains([]string{"inproc", "remote", "wasm"}, rt) || slices.Contains(r.Runtimes[:i], rt) {
			f(RuleSchema, "runtimes %q is not a set of inproc, remote and wasm", r.Runtimes)
			break
		}
	}
	if _, ok := open(r.License); !ok {
		f(RuleSchema, "license %q is not an SPDX license expression", r.License)
	}
	var q struct {
		PluginAPI      string              `json:"pluginApi"`
		RemoteProtocol []int               `json:"remoteProtocol"`
		Definitions    map[string][]string `json:"definitions"`
	}
	dec := json.NewDecoder(bytes.NewReader(r.Requires))
	if strict {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(&q); err != nil || q.Definitions == nil {
		f(RuleSchema, "requires is not requires of plugin.yaml, with definitions and each version a string")
	}
	for _, in := range r.Integrates {
		_, ok := open(in.License)
		if !ok && in.License != "" || !kebab(in.System) || in.Versions == "" || len(in.Tested) == 0 || in.Credential != "read-only" && in.Credential != "broader" {
			f(RuleSchema, "an entry of integrates is not {system, versions, tested, credential, license} of plugin.yaml")
		}
	}
	for _, a := range r.Attestations {
		if a.Type == "" || !digest(a.Digest) || !slices.Contains([]string{"", "replay", "live"}, a.Level) {
			f(RuleSchema, "an entry of attestations is not {type, digest, level}, level being replay or live")
		}
	}
	for i, c := range r.Compat {
		if !version(c.Release) || c.Checked.IsZero() || !slices.Contains([]string{SuitePassed, GatePassed, Incompatible, Failed}, c.Status) {
			f(RuleSchema, "compat holds the status %q of the release %q: a status is %s, %s, %s or %s, with a release and when it was checked",
				c.Status, c.Release, SuitePassed, GatePassed, Incompatible, Failed)
		} else if i > 0 && semver.Compare("v"+r.Compat[i-1].Release, "v"+c.Release) <= 0 {
			f(RuleSchema, "compat is sorted, the newest release first and each once")
		}
	}
	return out
}

// publicKey reports whether s is a key as trust.yaml takes one (ADR-020 decisions 2 and 4).
func publicKey(s string) bool {
	b, rest := pem.Decode([]byte(s))
	if b == nil || !strings.HasPrefix(strings.TrimSpace(s), "-----BEGIN ") || b.Type != "PUBLIC KEY" || len(b.Headers) > 0 || strings.TrimSpace(string(rest)) != "" {
		return false
	}
	k, err := x509.ParsePKIXPublicKey(b.Bytes)
	ec, ok := k.(*ecdsa.PublicKey)
	return err == nil && ok && ec.Curve == elliptic.P256()
}
