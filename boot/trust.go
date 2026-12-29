// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"cmp"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// The readers of the trust inputs of the gate (ADR-020): the attestation statement,
// trust.yaml and the records that aiopsctl wrote under $AIOPS_HOME/verified/. Boot
// reads what aiopsctl verified and recorded, and verifies no signature itself
// (08-profiles-roadmap-adrs.md:404; ADR-020 decision 12).

// AttestationType is the predicate type of the conformance attestation (ADR-020
// decision 25), carried by an in-toto Statement v1 (ADR-020 decision 9).
const (
	AttestationType = "https://github.com/mutex-solutions/aiops-platform/attestation/conformance/v1"
	statementType   = "https://in-toto.io/Statement/v1"
)

// Attestation is a conformance attestation as read (ADR-020 decision 9; ADR-060
// decision 18):
//
//	{"_type": "https://in-toto.io/Statement/v1",
//	 "subject": [{"name": "<plugin id>@<version>", "digest": {"sha256": "<hex>"}}],
//	 "predicateType": AttestationType,
//	 "predicate": {
//	   "definitions": {"<name>": {"version": "<major>.<minor>", "suite": <n>, "halves": ["obligations", "guard"]}},
//	   "scenario": {"name": "<name>", "version": <n>, "halves": ["<half>"]},
//	   "notRun": ["<generated test>"],
//	   "runtimes": ["inproc", "remote"]}}
//
// One subject, whose digest is that of what the gate admits; definitions names every
// definition of requires, with suite and halves for each that a suite ran on (ADR-060
// decision 56); scenario is a pack's (ADR-060 decision 49); runtimes, a set written
// sorted, names the runtimes in which step 5 ran the suites, and a pack's names none
// (ADR-020 decision 42). The predicate is frozen-additive, so a field the reader does not
// know is ignored.
type Attestation struct {
	Name, Digest string // the subject: "<plugin id>@<version>" and "sha256:<hex>"
	Definitions  map[string]AttestedDefinition
	Scenario     *AttestedScenario
	NotRun       []string
	Runtimes     []string
}

// AttestedDefinition is one entry of definitions. Suite is nil for a definition the
// plugin only consumes, and Halves lists obligations, guard or both.
type AttestedDefinition struct {
	Version string
	Suite   *int
	Halves  []string
}

// AttestedScenario is the scenario a pack ran, with the halves that ran.
type AttestedScenario struct {
	Name    string
	Version int
	Halves  []string
}

// ReadAttestation reads the statement data, the content of file.
func ReadAttestation(file string, data []byte) (Attestation, error) {
	fail := func(format string, a ...any) (Attestation, error) {
		return Attestation{}, &Error{File: file, Rule: RuleAttestation, Msg: fmt.Sprintf(format, a...)}
	}
	if len(data) > MaxFileBytes {
		return fail("a statement is larger than %d bytes", MaxFileBytes)
	}
	var st struct {
		Type    string `json:"_type"`
		Subject []struct {
			Name   string
			Digest map[string]string
		}
		PredicateType string
		Predicate     struct {
			Definitions map[string]AttestedDefinition
			Scenario    *AttestedScenario
			NotRun      []string
			Runtimes    []string
		}
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return fail("not a statement: %v", err)
	}
	// A reason names no value of the statement that the reader did not hold to its grammar,
	// so it holds no text that the artifact supplied (ADR-061 decision 52, its note of
	// 2026-12-07).
	switch {
	case st.Type != statementType:
		return fail("_type is not %s", statementType)
	case st.PredicateType != AttestationType:
		return fail("predicateType is not %s", AttestationType)
	case len(st.Subject) != 1:
		return fail("a statement names one subject, not %d", len(st.Subject))
	case st.Predicate.Definitions == nil:
		return fail("the predicate states definitions")
	}
	sub, p := st.Subject[0], st.Predicate
	id, version, _ := strings.Cut(sub.Name, "@")
	digest := "sha256:" + sub.Digest["sha256"]
	if !okManifestID(id) || !okSemver(version) || !okDigest(digest) {
		return fail("the subject is not <plugin id>@<version> with a sha256 digest")
	}
	for _, name := range slices.Sorted(maps.Keys(p.Definitions)) {
		d := p.Definitions[name]
		if !okKebab(name) {
			return fail("definitions names a definition that is not kebab-case")
		}
		if !okMajorMinor(d.Version) || d.Suite != nil && *d.Suite < 0 || d.Suite == nil && d.Halves != nil ||
			!okList(d.Halves, oneOf("obligations", "guard")) {
			return fail("definitions %s is not {version, suite, halves}, with halves of obligations and guard only beside suite", name)
		}
	}
	if s := p.Scenario; s != nil && (!okKebab(s.Name) || s.Version < 1 || len(s.Halves) == 0 || !okList(s.Halves, okKebab)) {
		return fail("the scenario is not {name, version, halves}, with a version of 1 or more and at least one half")
	}
	if !okList(p.NotRun, func(s string) bool { return s != "" }) {
		return fail("notRun lists a test once, by name")
	}
	if !okList(p.Runtimes, oneOf("inproc", "remote")) || !slices.IsSorted(p.Runtimes) {
		return fail("runtimes is a set of inproc and remote, written sorted (ADR-020 decision 42)")
	}
	return Attestation{Name: sub.Name, Digest: digest, Definitions: p.Definitions, Scenario: p.Scenario, NotRun: p.NotRun, Runtimes: p.Runtimes}, nil
}

// ReleaseRoot in Trust.Distributions stands for the default release root, whose key
// the release binary carries (ADR-020 decision 13).
const ReleaseRoot = "release"

// Trust is trust.yaml, from the home or --trust (ADR-020; ADR-073 decision 19):
//
//	signers:                            optional
//	  - key: <PEM PUBLIC KEY>           an ECDSA P-256 key (ADR-020 decision 2)
//	    ids: [<owner>/<name> | <owner>/*]   neither owner aiops nor contrib
//	    runtimes: [inproc, remote]      optional: without, the entry covers packs only
//	    signed: [<key or hook>]         optional: the signed keys and hooks it is trusted for
//	    requireAttestations: [<predicate type>]   optional: what each artifact of it carries
//	distributions:                      optional: absent, the release root alone
//	  - key: release | <PEM PUBLIC KEY>
//	allowUnsigned: [<plugin id>]        optional
//	indexes:                            optional: none by default
//	  - name: <index name>              each name once
//	    url: https://<host>/<path>      of the document, its signature beside it
//	    key: release | <PEM PUBLIC KEY> the key that signs the document
//	    ids: [<owner>/<name> | <owner>/*]   what it may list; aiops and contrib with release only
//	    requireAttestations: [<predicate type>]   optional
//
// A key is held by its id, the base64 of the SHA-256 of its DER form (ADR-020 decision
// 4). Sets are written sorted. indexes and requireAttestations are fields of S6a (ADR-020
// decision 47; ADR-067 decisions 17 and 18).
type Trust struct {
	Signers       []TrustSigner
	Distributions []string // key ids, ReleaseRoot among them by default
	AllowUnsigned []string
	Indexes       []TrustIndex
	Additions     string
	Confirmers    []string
}

// TrustSigner is one entry of signers. RequireAttestations lists the predicate types that
// an artifact which the entry covers carries, each verified with its key.
type TrustSigner struct {
	KeyID                 string
	IDs, Runtimes, Signed []string
	RequireAttestations   []string
}

// TrustIndex is one entry of indexes. KeyID is ReleaseRoot for the release key. Boot
// contacts no index and verifies no signature of one: check 5 reads Name, IDs and
// RequireAttestations of the entry that a record names.
type TrustIndex struct {
	Name, URL, KeyID         string
	IDs, RequireAttestations []string
}

// WithTrust replaces only trust.yaml. A named override is required, not a fallback.
func WithTrust(home, files fs.FS, name string) (fs.FS, error) {
	if name == "" {
		return home, nil
	}
	p, err := rel(name)
	if err != nil {
		return nil, err
	}
	return trustOverlay{FS: orNone(home), file: File{FS: orNone(files), Path: p}, name: name}, nil
}

type trustOverlay struct {
	fs.FS
	file File
	name string
}

func (o trustOverlay) Open(name string) (fs.File, error) {
	if name != "trust.yaml" {
		return o.FS.Open(name)
	}
	f, err := o.file.FS.Open(o.file.Path)
	if err != nil {
		return nil, errors.New(err.Error()) // one that is missing is no home without a trust.yaml
	}
	return f, nil
}

// ReadTrust reads trust.yaml of home. With no such file the release root alone is
// trusted.
func ReadTrust(home fs.FS) (Trust, error) {
	t := Trust{Distributions: []string{ReleaseRoot}, Additions: "two-people"}
	r, root, err := readHome(home, "trust.yaml", RuleTrust)
	o, named := home.(trustOverlay)
	if named && err != nil {
		err = fmt.Errorf("--trust %s: %w", o.name, err)
	}
	if r == nil {
		return t, err
	}
	if named {
		r.file = o.name
	}
	f := r.fields(root, "trust.yaml", []string{"signers", "distributions", "allowUnsigned", "indexes", "additions", "confirmers"})
	t.Additions = cmp.Or(r.word(f["additions"], "additions", oneOf("two-people", "one-person", "off")), t.Additions)
	t.Confirmers = r.set(f["confirmers"], "confirmers", func(s string) bool {
		issuer, sub, _ := strings.Cut(s, "#")
		return issuer != "" && sub != "" && !strings.ContainsAny(s, "\r\n\u0085\u2028\u2029")
	})
	for _, c := range r.list(f["signers"], "signers") {
		e := r.fields(c, "a signer", []string{"key", "ids", "runtimes", "signed", "requireAttestations"}, "key", "ids")
		s := TrustSigner{KeyID: r.key(e["key"], false), IDs: r.set(e["ids"], "ids", okPattern),
			Runtimes: r.set(e["runtimes"], "runtimes", oneOf("inproc", "remote")), Signed: r.set(e["signed"], "signed", okHook),
			RequireAttestations: r.set(e["requireAttestations"], "requireAttestations", okPredicateType)}
		if len(s.IDs) == 0 {
			r.fail(c, "a signer lists at least one id pattern")
		}
		t.Signers = append(t.Signers, s)
	}
	if n := f["distributions"]; n != nil {
		t.Distributions = []string{}
		for _, c := range r.list(n, "distributions") {
			id := r.key(r.fields(c, "a distribution", []string{"key"}, "key")["key"], true)
			if slices.Contains(t.Distributions, id) {
				r.fail(c, "distributions lists one key twice")
			}
			t.Distributions = append(t.Distributions, id)
		}
	}
	t.AllowUnsigned = r.set(f["allowUnsigned"], "allowUnsigned", okManifestID)
	for _, c := range r.list(f["indexes"], "indexes") {
		e := r.fields(c, "an index", []string{"name", "url", "key", "ids", "requireAttestations"}, "name", "url", "key", "ids")
		x := TrustIndex{Name: r.word(e["name"], "name", okKebab), URL: r.word(e["url"], "url", okIndexURL), KeyID: r.key(e["key"], true)}
		// The release key alone signs what lists a reserved owner, so no other index can
		// shadow aiops/* or contrib/* (ADR-048 decision 14).
		valid := okPattern
		if x.KeyID == ReleaseRoot {
			valid = okAnyPattern
		}
		x.IDs = r.set(e["ids"], "ids", valid)
		x.RequireAttestations = r.set(e["requireAttestations"], "requireAttestations", okPredicateType)
		if len(x.IDs) == 0 {
			r.fail(c, "an index lists at least one id pattern")
		}
		if _, twice := t.index(x.Name); twice {
			r.fail(c, "indexes names %s twice", x.Name)
		}
		t.Indexes = append(t.Indexes, x)
	}
	if r.err != nil {
		return Trust{}, r.err
	}
	return t, nil
}

// index returns the entry of indexes that is named name.
func (t Trust) index(name string) (TrustIndex, bool) {
	i := slices.IndexFunc(t.Indexes, func(x TrustIndex) bool { return x.Name == name })
	if i < 0 {
		return TrustIndex{}, false
	}
	return t.Indexes[i], true
}

// key reads a PEM PUBLIC KEY block of an ECDSA P-256 key, or with release the word
// release, and returns its id.
func (r *mreader) key(n *yaml.Node, release bool) string {
	s := r.str(n, "key")
	if r.err != nil || release && s == ReleaseRoot {
		return s
	}
	b, rest := pem.Decode([]byte(s))
	if b == nil || !strings.HasPrefix(strings.TrimSpace(s), "-----BEGIN ") || b.Type != "PUBLIC KEY" || len(b.Headers) > 0 ||
		strings.TrimSpace(string(rest)) != "" {
		r.fail(n, "key holds one PEM block PUBLIC KEY and nothing else")
		return ""
	}
	k, err := x509.ParsePKIXPublicKey(b.Bytes)
	if ec, ok := k.(*ecdsa.PublicKey); err != nil || !ok || ec.Curve != elliptic.P256() {
		r.fail(n, "key is not an ECDSA P-256 public key (ADR-020 decision 2)")
	}
	sum := sha256.Sum256(b.Bytes)
	return base64.StdEncoding.EncodeToString(sum[:])
}

// okPattern reports whether s is an id pattern, <owner>/<name> or <owner>/*, of an
// owner other than aiops and contrib, which only the release table admits (ADR-020
// decision 6).
func okPattern(s string) bool {
	return okAnyPattern(s) && !strings.HasPrefix(s, "aiops/") && !strings.HasPrefix(s, "contrib/")
}

// okAnyPattern reports whether s is an id pattern of any owner.
func okAnyPattern(s string) bool {
	owner, name, ok := strings.Cut(s, "/")
	return ok && okKebab(owner) && (name == "*" || okKebab(name))
}

// matches reports whether one of patterns covers the plugin id.
func matches(patterns []string, id string) bool {
	owner, _, _ := strings.Cut(id, "/")
	return slices.Contains(patterns, id) || slices.Contains(patterns, owner+"/*")
}

// okPredicateType reports whether s is a predicate type, an https URI, in characters that
// a YAML list and a log line hold as they are; the operations plugin writes no other into
// a record.
func okPredicateType(s string) bool {
	return len(s) <= 512 && regexp.MustCompile(`^https://[A-Za-z0-9.-]+(:[0-9]+)?(/[A-Za-z0-9._~/?=%@+-]*)?$`).MatchString(s)
}

// okIndexURL reports whether s is where an index document is fetched from: https, or http
// on the loopback of the machine, with no user, query or fragment, since the signature is
// at the same URL with a suffix (ADR-067 decision 17).
func okIndexURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.Path == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || strings.Contains(s, "#") {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || ip != nil && ip.IsLoopback())
}

// Unsigned is the signer of a record whose artifact allowUnsigned admitted (ADR-020
// decision 8).
const Unsigned = "unsigned"

// Record is the record.yaml of a directory verified/sha256-<hex>/ that aiopsctl wrote
// after it verified the digest the directory is named by (ADR-020 decision 10):
//
//	kind: artifact | distribution
//	digest: sha256:<hex>          the digest of the directory's name
//	signer: <key id> | unsigned   unsigned for an artifact only
//	id: <plugin id>               an artifact only, as are version and runtimes
//	version: <semantic version>
//	runtimes: [inproc, remote]    a set, empty for a pack
//	module: {path, version, sum}  exactly when runtimes holds inproc
//	index: <index name>           an artifact only, whose spec resolved through that index
//	attestations: [<predicate type>]   an artifact only: what verified with the signer's key
//	                              beside the conformance attestation, a set
//
// A module states version and sum, or neither for a module of a build inside the
// repository, which the signed manifest lists by its path (ADR-020 decision 28).
//
// Attestation is attestation.json beside the record of an artifact, the statement
// aiopsctl verified, and nil when there is none; ReadAttestation reads it.
type Record struct {
	Kind, Digest, Signer string
	ID, Version          string
	Runtimes             []string
	Module               *GoModule
	Attestation          []byte
	Index                string
	Attestations         []string
}

// GoModule is a Go module as build information records it (ADR-020 decision 12).
// Version and Sum are empty for the main module, a replaced module and a directory
// that replaces one (ADR-020 decision 28).
type GoModule struct{ Path, Version, Sum string }

// ReadRecord reads the record of digest under verified/ of home. A missing record is
// a RuleMissing error.
func ReadRecord(home fs.FS, digest string) (Record, error) {
	dir := "verified/" + strings.Replace(digest, ":", "-", 1)
	if !okDigest(digest) {
		return Record{}, &Error{File: dir, Rule: RuleRecord, Msg: fmt.Sprintf("digest %q is not sha256:<hex>", digest)}
	}
	file := dir + "/record.yaml"
	r, root, err := readHome(home, file, RuleRecord)
	if r == nil {
		return Record{}, cmp.Or(err, fileError(file, fs.ErrNotExist))
	}
	f := r.fields(root, "record.yaml", []string{"kind", "digest", "signer", "id", "version", "runtimes", "module", "index", "attestations"},
		"kind", "digest", "signer")
	rec := Record{Kind: r.word(f["kind"], "kind", oneOf("artifact", "distribution")), Digest: r.word(f["digest"], "digest", okDigest),
		Signer: r.word(f["signer"], "signer", func(s string) bool { return okHash32(s) || s == Unsigned }),
		ID:     r.word(f["id"], "id", okManifestID), Version: r.word(f["version"], "version", okSemver),
		Runtimes: r.set(f["runtimes"], "runtimes", oneOf("inproc", "remote")), Index: r.word(f["index"], "index", okKebab),
		Attestations: r.set(f["attestations"], "attestations", okPredicateType)}
	art := rec.Kind == "artifact"
	switch {
	case rec.Digest != digest:
		r.fail(f["digest"], "the record of %s vouches for %s", digest, rec.Digest)
	case (f["id"] != nil) != art || (f["version"] != nil) != art || (f["runtimes"] != nil) != art:
		r.fail(root, "a record states id, version and runtimes exactly when its kind is artifact")
	case !art && (f["index"] != nil || f["attestations"] != nil):
		r.fail(root, "a record states index and attestations only when its kind is artifact")
	case (f["module"] != nil) != slices.Contains(rec.Runtimes, "inproc"):
		r.fail(root, "a record states module exactly when runtimes holds inproc")
	case !art && rec.Signer == Unsigned:
		r.fail(f["signer"], "a record of a distribution names the key that signed it")
	}
	if n := f["module"]; n != nil {
		m := r.gomod(r.fields(n, "module", []string{"path", "version", "sum"}, "path"), "module")
		rec.Module = &m
	}
	if r.err != nil {
		return Record{}, r.err
	}
	if art {
		rec.Attestation, err = readFile(File{FS: home, Path: dir + "/attestation.json"})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Record{}, fileError(dir+"/attestation.json", err)
		}
	}
	return rec, nil
}

// ReadCurrent reads verified/current of home, the digest of the distribution manifest
// that dist use verified last, one line (ADR-020 decision 12), or "" when there is
// none.
func ReadCurrent(home fs.FS) (string, error) {
	const file = "verified/current"
	data, err := readFile(File{FS: home, Path: file})
	s := strings.TrimSuffix(string(data), "\n")
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", nil
	case err != nil:
		return "", fileError(file, err)
	case !okDigest(s):
		return "", &Error{File: file, Rule: RuleRecord, Msg: "verified/current holds one line, sha256:<hex>"}
	}
	return s, nil
}

// gomod reads the fields path, version and sum of a Go module, version and sum both or
// neither.
func (r *mreader) gomod(f map[string]*yaml.Node, what string) GoModule {
	m := GoModule{Path: r.word(f["path"], what+" path", okPath), Version: r.word(f["version"], what+" version", okGoVersion),
		Sum: r.word(f["sum"], what+" sum", okSum)}
	if (m.Version == "") != (m.Sum == "") {
		r.fail(f["path"], "%s %s states version and sum, both or neither", what, m.Path)
	}
	return m
}

// okGoVersion reports whether s is a Go module version: v and a semantic version.
func okGoVersion(s string) bool {
	v, ok := strings.CutPrefix(s, "v")
	return ok && okSemver(v)
}

// okHash32 reports whether s is the standard base64 of 32 bytes, as a key id and the
// hash of an h1: sum are.
func okHash32(s string) bool {
	b, err := base64.StdEncoding.DecodeString(s)
	return len(s) == 44 && err == nil && len(b) == 32
}

// readHome returns a reader of file of home under rule, or three nils when the file
// does not exist.
func readHome(home fs.FS, file string, rule Rule) (*mreader, *yaml.Node, error) {
	data, err := readFile(File{FS: home, Path: file})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fileError(file, err)
	}
	return newReader(file, data, rule, MaxFileBytes, file)
}

// okList reports whether every entry of list satisfies valid and none is there twice.
func okList(list []string, valid func(string) bool) bool {
	for i, s := range list {
		if !valid(s) || slices.Contains(list[:i], s) {
			return false
		}
	}
	return true
}

// okDigest reports whether s is "sha256:" and 64 lowercase hex digits.
func okDigest(s string) bool {
	h, ok := strings.CutPrefix(s, "sha256:")
	return ok && len(h) == 64 && strings.Trim(h, "0123456789abcdef") == ""
}
