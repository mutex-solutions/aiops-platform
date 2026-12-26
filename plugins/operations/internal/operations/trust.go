// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"bytes"
	"cmp"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/signing"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// trust.yaml, one file per site under the home (ADR-020 decision 5): what trust add
// appends to it and what Home and dist use read of it. boot reads the same file with
// its own reader (boot.ReadTrust); what trust add writes keeps that reader's rules:
// sets sorted and unique, a key one PEM block of an ECDSA P-256 public key, and the
// default root first in a distributions field that trust add creates.

// entry is the entry that trust add or index add appends to list: a signer, a distribution root
// or an index, whose key pem is the word release for the release key.
type entry struct {
	list, name, url                 string
	pem, id                         string
	ids, runtimes, signed, requires []string
}

// trustEntry checks the form of a trust add and reads its key file. A refusal writes
// nothing.
func trustEntry(r def.TrustRequest) (entry, error) {
	if err := def.TrustForm(r); err != nil {
		return entry{}, err
	}
	_, id, pem, err := publicKey(r.KeyFile)
	e := entry{list: "signers", pem: pem, id: id, ids: set(r.IDs), runtimes: set(r.Runtimes), signed: set(r.Signed)}
	if r.Distribution {
		e.list = "distributions"
	}
	return e, err
}

func set(s []string) []string { return slices.Compact(slices.Sorted(slices.Values(s))) }

// publicKey reads the public key file p: the key, its id and its PEM block.
func publicKey(p string) (*ecdsa.PublicKey, string, string, error) {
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

// appendTrust returns trust.yaml at file with e appended, the rest of the file kept,
// comments included. It refuses a distribution key that the file lists already, and an index that
// the reader refuses in it, one of a name that the file has among them.
func appendTrust(file string, e entry) ([]byte, error) {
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
	if e.list == "indexes" {
		m.Content = []*yaml.Node{str("name", 0), str(e.name, 0), str("url", 0), str(e.url, 0)}
	}
	style := yaml.LiteralStyle
	if e.pem == def.Release {
		style = 0
	}
	m.Content = append(m.Content, str("key", 0), str(e.pem, style))
	for _, f := range []struct {
		name string
		vals []string
	}{{"ids", e.ids}, {"runtimes", e.runtimes}, {"signed", e.signed}, {"requireAttestations", e.requires}} {
		if len(f.vals) > 0 {
			s := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
			for _, v := range f.vals {
				s.Content = append(s.Content, str(v, 0))
			}
			m.Content = append(m.Content, str(f.name, 0), s)
		}
	}
	seq, created, err := list(e.list)
	if err != nil {
		return nil, err
	}
	dist := e.list == "distributions"
	if dist && created {
		// Adding a site key never drops the default root (ADR-020 decision 13).
		seq.Content = append(seq.Content, &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{str("key", 0), str(def.Release, 0)}})
	}
	for _, c := range seq.Content {
		var d struct{ Key string }
		if dist && c.Decode(&d) == nil && d.Key != def.Release {
			if _, id, err := signing.LoadPublicKey([]byte(d.Key)); err == nil && id == e.id {
				return nil, refused("distributions of %s lists the key %s already", file, e.id)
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
	if e.list == "indexes" {
		if _, err := parseTrust(file, out.Bytes()); err != nil {
			return nil, refused("%v", err)
		}
	}
	return out.Bytes(), nil
}

// trust is what the library reads of trust.yaml.
type trust struct {
	signers    []def.Signer
	signerKeys []*ecdsa.PublicKey // the key of each signer
	requires   []demand           // the required attestations of each signer
	dists      []string           // key ids, def.Release among them; nil when the field is absent
	distKeys   []trustKey
	allow      []string
	indexes    []trustedIndex
}

type trustKey struct {
	id  string
	pub *ecdsa.PublicKey
}

// demand is requireAttestations of one entry: who asks, and the predicate types.
type demand struct {
	who   string
	types []string
}

// trustedIndex is an entry of indexes (ADR-067 decision 17). key verifies the document,
// and with id def.Release it is that of the release root, which the binary carries and this
// reader leaves nil.
type trustedIndex struct {
	name, url string
	key       trustKey
	ids       []string
	demand
}

// lacks says which required attestation is not among types, the predicate types that
// verified beside the conformance attestation, or "" where none is missing.
func (d demand) lacks(types []string) string {
	for _, t := range d.types {
		if t != attestationURI && !slices.Contains(types, t) {
			return fmt.Sprintf("holds no verified attestation %s, which %s requires in trust.yaml (ADR-067 decision 18)", t, d.who)
		}
	}
	return ""
}

// lacks holds an artifact to every entry of signers that covers it with its key.
func (t trust) lacks(signer, id string, runtimes, types []string) string {
	for i, d := range t.requires {
		if s := t.signers[i]; s.KeyID == signer && covers(s, id, runtimes) {
			if why := d.lacks(types); why != "" {
				return why
			}
		}
	}
	return ""
}

// index returns the entry of indexes that is named name, an empty one for none.
func (t trust) index(name string) trustedIndex {
	i := slices.IndexFunc(t.indexes, func(x trustedIndex) bool { return x.name == name })
	if i < 0 {
		return trustedIndex{}
	}
	return t.indexes[i]
}

// unlisted says why the index named name, through which the artifact id came, may not
// have listed it; "" where it may, or where the artifact came through none.
func (t trust) unlisted(name, id string) string {
	x := t.index(name)
	owner, _, _ := strings.Cut(id, "/")
	switch {
	case name == "" || slices.Contains(x.ids, id) || slices.Contains(x.ids, owner+"/*"):
		return ""
	case x.name == "":
		return fmt.Sprintf("came through the index %s, which indexes of trust.yaml does not name", name)
	}
	return fmt.Sprintf("came through the index %s, which trust.yaml lets list %v and not %s", name, x.ids, id)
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

// readTrust reads trust.yaml at file; a missing file reads empty. It refuses what boot
// refuses, an unknown field among it, so that plugin start starts no unit that the next boot
// denies, and a demand that is misspelt is not dropped. boot/testdata/trust-verdicts.yaml holds
// the two readers together.
func readTrust(file string) (trust, error) {
	b, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return trust{}, nil
	}
	if err != nil {
		return trust{}, err
	}
	return parseTrust(file, b)
}

func parseTrust(file string, b []byte) (trust, error) {
	var f struct {
		Signers []struct {
			Key                   string
			IDs, Runtimes, Signed []string `yaml:",flow"`
			RequireAttestations   []string `yaml:"requireAttestations"`
		}
		Distributions *[]struct{ Key string }
		AllowUnsigned []string `yaml:"allowUnsigned"`
		Indexes       []struct {
			Name, URL, Key      string
			IDs                 []string
			RequireAttestations []string `yaml:"requireAttestations"`
		}
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := cmp.Or(plainText(b), dec.Decode(&f)); err != nil {
		return trust{}, fmt.Errorf("%s: %w", file, err)
	}
	if dec.Decode(new(any)) != io.EOF {
		return trust{}, fmt.Errorf("%s: more than one YAML document", file)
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
	root := func(key, what string) (trustKey, error) {
		if key == def.Release {
			return trustKey{id: def.Release}, nil
		}
		pub, id, err := signing.LoadPublicKey([]byte(key))
		if err != nil {
			err = fmt.Errorf("%s: %s: %w", file, what, err)
		}
		return trustKey{id: id, pub: pub}, err
	}
	t := trust{allow: f.AllowUnsigned}
	if i := slices.IndexFunc(t.allow, func(s string) bool { return !okID(s) }); i >= 0 {
		return trust{}, fmt.Errorf("%s: allowUnsigned names %q, which is no plugin id", file, t.allow[i])
	}
	if err := sets(t.allow); err != nil {
		return trust{}, fmt.Errorf("%s: allowUnsigned: %w", file, err)
	}
	for _, s := range f.Signers {
		pub, id, err := signing.LoadPublicKey([]byte(s.Key))
		if err != nil {
			return trust{}, fmt.Errorf("%s: a signer: %w", file, err)
		}
		if err := cmp.Or(def.TrustForm(def.TrustRequest{IDs: s.IDs, Runtimes: s.Runtimes, Signed: s.Signed}), sets(s.IDs, s.Runtimes, s.Signed), demands(s.RequireAttestations)); err != nil {
			return trust{}, fmt.Errorf("%s: signer %s: %w", file, id, err)
		}
		t.signers = append(t.signers, def.Signer{KeyID: id, IDs: s.IDs, Runtimes: s.Runtimes, Signed: s.Signed})
		t.signerKeys = append(t.signerKeys, pub)
		t.requires = append(t.requires, demand{"signer " + id, s.RequireAttestations})
	}
	if f.Distributions != nil {
		t.dists = []string{}
		for _, d := range *f.Distributions {
			k, err := root(d.Key, "a distribution")
			if err == nil && slices.Contains(t.dists, k.id) {
				err = fmt.Errorf("%s: distributions lists one key twice", file)
			}
			if err != nil {
				return trust{}, err
			}
			t.dists = append(t.dists, k.id)
			if k.pub != nil {
				t.distKeys = append(t.distKeys, k)
			}
		}
	}
	for _, x := range f.Indexes {
		k, err := root(x.Key, "the index "+x.Name)
		if err != nil {
			return trust{}, err
		}
		q := def.IndexRequest{Name: x.Name, URL: x.URL, IDs: x.IDs, RequireAttestations: x.RequireAttestations}
		if k.id == def.Release { // it alone signs what lists a reserved owner (ADR-048 decision 14)
			q.KeyFile = def.Release
		}
		if err = def.IndexForm(q); err == nil && t.index(x.Name).name != "" {
			err = errors.New("the name is there twice")
		}
		if err = cmp.Or(err, sets(x.IDs, x.RequireAttestations)); err != nil {
			return trust{}, fmt.Errorf("%s: the index %s: %w", file, x.Name, err)
		}
		t.indexes = append(t.indexes, trustedIndex{name: x.Name, url: x.URL, key: k, ids: x.IDs, demand: demand{"the index " + x.Name, x.RequireAttestations}})
	}
	return t, nil
}
