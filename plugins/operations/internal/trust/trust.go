// SPDX-License-Identifier: Apache-2.0

// Package trust is the site's trust.yaml (ADR-020 decision 5; ADR-073 decisions 17 and 19): what trust add
// appends to it and what the library reads of it. boot reads the same file with its own reader
// (boot.ReadTrust), and boot/testdata/trust-verdicts.yaml holds the two together; what trust add writes
// keeps that reader's rules: sets sorted and unique, a key one PEM block of an ECDSA P-256 public key,
// and the default root first in a distributions field that trust add creates.
package trust

import (
	"bytes"
	"cmp"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/signing"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// AttestationURI is the predicate type of the conformance attestation, which every artifact has.
const AttestationURI = "https://github.com/mutex-solutions/aiops-platform/attestation/conformance/v1"

// refused is the error of what the rules refuse, as the library answers it.
func refused(format string, a ...any) error {
	return fmt.Errorf("%w: %s", def.ErrRefused, fmt.Sprintf(format, a...))
}

// Entry is the entry that trust add or index add appends to List: a signer, a distribution root
// or an index, whose PEM is the word release for the release key.
type Entry struct {
	List, Name, URL                 string
	PEM, ID                         string
	IDs, Runtimes, Signed, Requires []string
}

// SignerEntry checks the form of a trust add and reads its key file. A refusal writes
// nothing.
func SignerEntry(r def.TrustRequest) (Entry, error) {
	if err := def.TrustForm(r); err != nil {
		return Entry{}, err
	}
	_, id, pem, err := PublicKey(r.KeyFile)
	e := Entry{List: "signers", PEM: pem, ID: id, IDs: Set(r.IDs), Runtimes: Set(r.Runtimes), Signed: Set(r.Signed)}
	if r.Distribution {
		e.List = "distributions"
	}
	return e, err
}

// Set returns s sorted, each entry once, as both readers want a list.
func Set(s []string) []string { return slices.Compact(slices.Sorted(slices.Values(s))) }

// PublicKey reads the public key file p: the key, its id and its PEM block.
func PublicKey(p string) (*ecdsa.PublicKey, string, string, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, "", "", refused("read the public key: %v", err)
	}
	pub, id, err := signing.LoadPublicKey(b)
	if err != nil {
		return nil, "", "", refused("%s: %v", p, err)
	}
	return pub, id, strings.TrimSpace(string(b)) + "\n", nil
}

// Append returns trust.yaml at file with e appended, the rest of the file kept,
// comments included. It refuses a distribution key that the file lists already, and an index that
// the reader refuses in it, one of a name that the file has among them.
func Append(file string, e Entry) ([]byte, error) {
	b, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, refused("%s does not read: %v", file, err)
	}
	if len(doc.Content) == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, refused("%s is not a mapping", file)
	}
	str := func(s string, style yaml.Style) *yaml.Node {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s, Style: style} // quoted where the text alone is no string
	}
	list := func(name string) (*yaml.Node, bool, error) {
		for i := 0; i+1 < len(root.Content); i += 2 {
			if root.Content[i].Value == name {
				if n := root.Content[i+1]; n.Kind == yaml.SequenceNode {
					return n, false, nil
				}
				return nil, false, refused("%s: %s is not a list", file, name)
			}
		}
		n := &yaml.Node{Kind: yaml.SequenceNode}
		root.Content = append(root.Content, str(name, 0), n)
		return n, true, nil
	}
	m := &yaml.Node{Kind: yaml.MappingNode}
	if e.List == "indexes" {
		m.Content = []*yaml.Node{str("name", 0), str(e.Name, 0), str("url", 0), str(e.URL, 0)}
	}
	style := yaml.LiteralStyle
	if e.PEM == def.Release {
		style = 0
	}
	m.Content = append(m.Content, str("key", 0), str(e.PEM, style))
	for _, f := range []struct {
		name string
		vals []string
	}{{"ids", e.IDs}, {"runtimes", e.Runtimes}, {"signed", e.Signed}, {"requireAttestations", e.Requires}} {
		if len(f.vals) > 0 {
			s := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
			for _, v := range f.vals {
				s.Content = append(s.Content, str(v, 0))
			}
			m.Content = append(m.Content, str(f.name, 0), s)
		}
	}
	seq, created, err := list(e.List)
	if err != nil {
		return nil, err
	}
	dist := e.List == "distributions"
	if dist && created {
		// Adding a site key never drops the default root (ADR-020 decision 13).
		seq.Content = append(seq.Content, &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{str("key", 0), str(def.Release, 0)}})
	}
	for _, c := range seq.Content {
		var d struct{ Key string }
		if dist && c.Decode(&d) == nil && d.Key != def.Release {
			if _, id, err := signing.LoadPublicKey([]byte(d.Key)); err == nil && id == e.ID {
				return nil, refused("distributions of %s lists the key %s already", file, e.ID)
			}
		}
	}
	seq.Content = append(seq.Content, m)
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := errors.Join(enc.Encode(&doc), enc.Close()); err != nil {
		return nil, err
	}
	if e.List == "indexes" {
		if _, err := Parse(file, out.Bytes()); err != nil {
			return nil, refused("%v", err)
		}
	}
	return out.Bytes(), nil
}

// File is what the library reads of trust.yaml.
type File struct {
	Signers    []def.Signer
	SignerKeys []*ecdsa.PublicKey // the key of each signer
	requires   []Demand           // the required attestations of each signer
	Dists      []string           // key ids, def.Release among them; nil when the field is absent
	DistKeys   []Key
	Allow      []string
	Indexes    []Index
	Additions  string
	Confirmers []string
}

// Key is a key by its id, or the release root by the word release, which has no Pub here.
type Key struct {
	ID  string
	Pub *ecdsa.PublicKey
}

// Demand is requireAttestations of one entry: who asks, and the predicate types.
type Demand struct {
	Who   string
	Types []string
}

// Index is an entry of indexes (ADR-067 decision 17). Key verifies the document,
// and with id def.Release it is that of the release root, which the binary carries and this
// reader leaves nil.
type Index struct {
	Name, URL string
	Key       Key
	IDs       []string
	Demand
}

// Lacks says which required attestation is not among types, the predicate types that
// verified beside the conformance attestation, or "" where none is missing.
func (d Demand) Lacks(types []string) string {
	for _, t := range d.Types {
		if t != AttestationURI && !slices.Contains(types, t) {
			return fmt.Sprintf("holds no verified attestation %s, which %s requires in trust.yaml (ADR-067 decision 18)", t, d.Who)
		}
	}
	return ""
}

// Lacks holds an artifact to every entry of signers that covers it with its key.
func (t File) Lacks(signer, id string, runtimes, types []string) string {
	for i, d := range t.requires {
		if s := t.Signers[i]; s.KeyID == signer && Covers(s, id, runtimes) {
			if why := d.Lacks(types); why != "" {
				return why
			}
		}
	}
	return ""
}

// Index returns the entry of indexes that is named name, an empty one for none.
func (t File) Index(name string) Index {
	i := slices.IndexFunc(t.Indexes, func(x Index) bool { return x.Name == name })
	if i < 0 {
		return Index{}
	}
	return t.Indexes[i]
}

// Unlisted says why the index named name, through which the artifact id came, may not
// have listed it; "" where it may, or where the artifact came through none.
func (t File) Unlisted(name, id string) string {
	x := t.Index(name)
	owner, _, _ := strings.Cut(id, "/")
	switch {
	case name == "" || slices.Contains(x.IDs, id) || slices.Contains(x.IDs, owner+"/*"):
		return ""
	case x.Name == "":
		return fmt.Sprintf("came through the index %s, which indexes of trust.yaml does not name", name)
	}
	return fmt.Sprintf("came through the index %s, which trust.yaml lets list %v and not %s", name, x.IDs, id)
}

// plainText refuses what boot's reader refuses of any trust.yaml, whose values are all texts,
// lists and mappings: an anchor, an alias, a tag, and a value that is absent or no text.
func plainText(b []byte) error {
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return err
	}
	var plain func(n *yaml.Node) error
	plain = func(n *yaml.Node) error {
		if n.Kind == yaml.AliasNode || n.Anchor != "" || n.Style&yaml.TaggedStyle != 0 || n.Kind == yaml.ScalarNode && n.ShortTag() != "!!str" {
			return fmt.Errorf("line %d holds an anchor, an alias, a tag, or a value that is no text", n.Line)
		}
		for _, c := range n.Content {
			if err := plain(c); err != nil {
				return err
			}
		}
		return nil
	}
	return plain(&doc)
}

const defaultAdditions = "two-people"

// ReadHome uses an explicit file when named, with no fallback if it does not read.
func ReadHome(home, file string) (File, error) {
	if file == "" {
		return Read(filepath.Join(home, "trust.yaml"))
	}
	if !filepath.IsAbs(file) {
		return File{}, fmt.Errorf("%w: the trust file %q is not an absolute path", def.ErrUsage, file)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return File{}, refused("read trust: %v", err)
	}
	t, err := Parse(file, b)
	if err != nil {
		return File{}, refused("%v", err)
	}
	return t, nil
}

// Read reads trust.yaml at file; a missing file reads with the defaults. It refuses what boot
// refuses, an unknown field among it, so that plugin start starts no unit that the next boot
// denies, and a demand that is misspelt is not dropped. boot/testdata/trust-verdicts.yaml holds
// the two readers together.
func Read(file string) (File, error) {
	b, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return File{Additions: defaultAdditions}, nil
	}
	if err != nil {
		return File{}, err
	}
	return Parse(file, b)
}

// Parse is Read of b, the content of file.
func Parse(file string, b []byte) (File, error) {
	var f struct {
		Signers []struct {
			Key                   string
			IDs, Runtimes, Signed []string `yaml:",flow"`
			RequireAttestations   []string `yaml:"requireAttestations"`
		}
		Distributions *[]struct{ Key string }
		AllowUnsigned []string `yaml:"allowUnsigned"`
		Additions     *string
		Confirmers    []string
		Indexes       []struct {
			Name, URL, Key      string
			IDs                 []string
			RequireAttestations []string `yaml:"requireAttestations"`
		}
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := cmp.Or(plainText(b), dec.Decode(&f)); err != nil {
		return File{}, fmt.Errorf("%s: %w", file, err)
	}
	if dec.Decode(new(any)) != io.EOF {
		return File{}, fmt.Errorf("%s: more than one YAML document", file)
	}
	// sets reads each list as boot does: every entry once, sorted.
	sets := func(lists ...[]string) error {
		for _, l := range lists {
			if !slices.IsSorted(l) || len(slices.Compact(slices.Clone(l))) != len(l) {
				return fmt.Errorf("%q is a set: each entry once, sorted", l)
			}
		}
		return nil
	}
	demands := func(types []string) error {
		if i := slices.IndexFunc(types, func(s string) bool { return !def.PredicateType(s) }); i >= 0 {
			return fmt.Errorf("requireAttestations names %q, which is no predicate type", types[i])
		}
		return sets(types)
	}
	// root reads the key of what, where the word release stands for the release root.
	root := func(key, what string) (Key, error) {
		if key == def.Release {
			return Key{ID: def.Release}, nil
		}
		pub, id, err := signing.LoadPublicKey([]byte(key))
		if err != nil {
			err = fmt.Errorf("%s: %s: %w", file, what, err)
		}
		return Key{ID: id, Pub: pub}, err
	}
	t := File{Allow: f.AllowUnsigned, Additions: defaultAdditions, Confirmers: f.Confirmers}
	if f.Additions != nil {
		t.Additions = *f.Additions
	}
	switch t.Additions {
	case defaultAdditions, "one-person", "off":
	default:
		return File{}, fmt.Errorf("%s: additions %q is not two-people, one-person or off", file, t.Additions)
	}
	for _, s := range t.Confirmers {
		issuer, sub, _ := strings.Cut(s, "#")
		if issuer == "" || sub == "" || strings.ContainsAny(s, "\r\n\u0085\u2028\u2029") {
			return File{}, fmt.Errorf("%s: confirmers names %q, which is not a one-line issuer#subject", file, s)
		}
	}
	if err := sets(t.Confirmers); err != nil {
		return File{}, fmt.Errorf("%s: confirmers: %w", file, err)
	}
	if i := slices.IndexFunc(t.Allow, func(s string) bool { return !OKID(s) }); i >= 0 {
		return File{}, fmt.Errorf("%s: allowUnsigned names %q, which is no plugin id", file, t.Allow[i])
	}
	if err := sets(t.Allow); err != nil {
		return File{}, fmt.Errorf("%s: allowUnsigned: %w", file, err)
	}
	for _, s := range f.Signers {
		pub, id, err := signing.LoadPublicKey([]byte(s.Key))
		if err != nil {
			return File{}, fmt.Errorf("%s: a signer: %w", file, err)
		}
		if err := cmp.Or(def.TrustForm(def.TrustRequest{IDs: s.IDs, Runtimes: s.Runtimes, Signed: s.Signed}), sets(s.IDs, s.Runtimes, s.Signed), demands(s.RequireAttestations)); err != nil {
			return File{}, fmt.Errorf("%s: signer %s: %w", file, id, err)
		}
		t.Signers = append(t.Signers, def.Signer{KeyID: id, IDs: s.IDs, Runtimes: s.Runtimes, Signed: s.Signed})
		t.SignerKeys = append(t.SignerKeys, pub)
		t.requires = append(t.requires, Demand{"signer " + id, s.RequireAttestations})
	}
	if f.Distributions != nil {
		t.Dists = []string{}
		for _, d := range *f.Distributions {
			k, err := root(d.Key, "a distribution")
			if err == nil && slices.Contains(t.Dists, k.ID) {
				err = fmt.Errorf("%s: distributions lists one key twice", file)
			}
			if err != nil {
				return File{}, err
			}
			t.Dists = append(t.Dists, k.ID)
			if k.Pub != nil {
				t.DistKeys = append(t.DistKeys, k)
			}
		}
	}
	for _, x := range f.Indexes {
		k, err := root(x.Key, "the index "+x.Name)
		if err != nil {
			return File{}, err
		}
		q := def.IndexRequest{Name: x.Name, URL: x.URL, IDs: x.IDs, RequireAttestations: x.RequireAttestations}
		if k.ID == def.Release { // it alone signs what lists a reserved owner (ADR-048 decision 14)
			q.KeyFile = def.Release
		}
		if err = def.IndexForm(q); err == nil && t.Index(x.Name).Name != "" {
			err = errors.New("the name is there twice")
		}
		if err = cmp.Or(err, sets(x.IDs, x.RequireAttestations)); err != nil {
			return File{}, fmt.Errorf("%s: the index %s: %w", file, x.Name, err)
		}
		t.Indexes = append(t.Indexes, Index{Name: x.Name, URL: x.URL, Key: k, IDs: x.IDs, Demand: Demand{"the index " + x.Name, x.RequireAttestations}})
	}
	return t, nil
}

// Covers reports whether the signer s covers the plugin id and every runtime of its
// manifest (ADR-020 decision 6).
func Covers(s def.Signer, id string, runtimes []string) bool {
	owner, _, _ := strings.Cut(id, "/")
	return (slices.Contains(s.IDs, id) || slices.Contains(s.IDs, owner+"/*")) &&
		!slices.ContainsFunc(runtimes, func(rt string) bool { return !slices.Contains(s.Runtimes, rt) })
}

// Listed are the indexes of t as the definition states them.
func (t File) Listed() []def.Index {
	var out []def.Index
	for _, x := range t.Indexes {
		out = append(out, def.Index{Name: x.Name, URL: x.URL, KeyID: x.Key.ID, IDs: x.IDs, RequireAttestations: x.Types})
	}
	return out
}

// OKID reports whether id is a plugin id: <owner>/<name>, each segment kebab-case
// (ADR-048 decisions 4 and 29).
func OKID(id string) bool {
	return regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*/[a-z][a-z0-9]*(-[a-z0-9]+)*$`).MatchString(id)
}
