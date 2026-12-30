// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/index"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/signing"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
)

// indexBox is the toolbox of these tests, which carries a mark and a tier and, where key is set, a
// release key.
type indexBox struct {
	installBox
	key []byte
}

func (indexBox) DenyList(context.Context) (launch.DenyList, error) {
	return launch.DenyList{Marks: []string{"acmemark"}, Tiers: []string{"premium"}}, nil
}

func (b indexBox) Release(context.Context, string) (launch.Release, error) {
	return launch.Release{Key: b.key}, nil
}

// market serves the documents of the indexes of a test, and counts what is asked of each path.
type market struct {
	t    *testing.T
	l    Library
	box  *packBox
	home string
	url  string
	// author is the prefix of the key of packed.
	author string
	mu     sync.Mutex
	files  map[string][]byte
	asked  map[string]int
}

func newMarket(t *testing.T) *market {
	t.Helper()
	m := &market{t: t, box: &packBox{sum: packSummary()}, home: filepath.Join(t.TempDir(), "home"), files: map[string][]byte{}, asked: map[string]int{}}
	m.l = Library{Box: indexBox{installBox: installBox{m.box}}, LockWait: time.Second}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.asked[q.URL.Path]++
		b, ok := m.files[q.URL.Path]
		if !ok {
			http.NotFound(w, q)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(s.Close)
	m.url = s.URL
	return m
}

func (m *market) put(path string, b []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.files[path] = b
}

// count is how often the document of the index name was fetched.
func (m *market) count(name string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.asked["/"+name+".json"]
}

// index adds an index called name of the ids to the home and returns the prefix of its key.
func (m *market) index(name string, ids ...string) string {
	m.t.Helper()
	prefix := generate(m.t, m.t.TempDir(), name)
	if _, err := m.l.AddIndex(m.t.Context(), def.IndexRequest{Caller: caller(), Home: m.home, Name: name, URL: m.url + "/" + name + ".json", KeyFile: prefix + ".pub", IDs: ids}); err != nil {
		m.t.Fatal(err)
	}
	return prefix
}

// document is a document of the index name at serial that lists ps.
func document(name string, serial uint64, ps ...index.Plugin) *index.Document {
	slices.SortFunc(ps, func(a, b index.Plugin) int { return strings.Compare(a.ID, b.ID) })
	return &index.Document{IndexVersion: index.Version, Name: name, Serial: serial, Expires: time.Now().UTC().Truncate(time.Second).Add(time.Hour), Plugins: append([]index.Plugin{}, ps...)}
}

func bytesOf(t testing.TB, d *index.Document) []byte {
	t.Helper()
	b, err := d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// publish serves b as the document of the index name, signed with the key at prefix.
func (m *market) publish(name, prefix string, b []byte) {
	m.t.Helper()
	pem, err := os.ReadFile(prefix + ".key")
	if err != nil {
		m.t.Fatal(err)
	}
	k, err := signing.LoadPrivateKey(pem, []byte("pw"))
	if err != nil {
		m.t.Fatal(err)
	}
	sig, err := signing.SignBlob(k, b)
	if err != nil {
		m.t.Fatal(err)
	}
	m.put("/"+name+".json", b)
	m.put("/"+name+".json"+signatureSuffix, sig)
}

const publisherKey = "-----BEGIN PUBLIC KEY-----\nMFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEDPUA/g3IPqH6QTcfQ0jRwcMFM0tN\n7yQPBey7pje6bz/JcApeDVyUU/8pRp2KZLPoQlYINAMey7QYvuqN7/5CSg==\n-----END PUBLIC KEY-----\n"

// listed is an entry of id with a release for each version, the newest first, at an artifact that
// does not exist.
func listed(id string, versions ...string) index.Plugin {
	owner, name, _ := strings.Cut(id, "/")
	p := index.Plugin{ID: id, Publisher: index.Publisher{ID: owner, Keys: []string{publisherKey}}, Title: "Acme connector for X", Source: "https://example.com/src",
		Support: &index.Support{URL: "https://example.com/help"}, Versions: []index.Release{}}
	for _, v := range versions {
		sum := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(id+v)))
		p.Versions = append(p.Versions, index.Release{Version: v, Artifact: "oci://registry.example/" + owner + "/" + name + "@" + sum, ManifestDigest: sum, Runtimes: []string{}, License: "Apache-2.0",
			Requires: []byte(`{"definitions":{}}`), Integrates: []index.Integration{{System: "x", Versions: ">=1", Tested: []string{"1.0"}, Credential: "read-only"}}, Attestations: []index.Attestation{}, Compat: []index.Compat{}})
	}
	return p
}

func (m *market) search(l Library, name string) ([]def.Found, error) {
	return l.Search(m.t.Context(), def.SearchRequest{Caller: caller(), Home: m.home, Index: name})
}

func TestOnlyTheOperatorsTrustFileSuppliesIndexAuthorities(t *testing.T) {
	m := newMarket(t)
	m.index("project", "acme/*")
	h := Home{Dir: m.home}
	put(t, h, "trust/added.yaml", "indexes: [{name: added, url: 'http://127.0.0.1:9999/index.json', key: release, ids: [acme/*]}]\n")
	put(t, h, "image.yaml", "not a valid image record\n")
	r, err := m.l.Home(t.Context(), def.HomeRequest{Home: m.home, IndexesOnly: true})
	if err != nil || len(r.Indexes) != 1 || r.Indexes[0].URL != m.url+"/project.json" {
		t.Fatalf("index authorities = %v, %v; want the operator's loopback index alone", r.Indexes, err)
	}
}

// Bytes that do not verify never reach the parser: a document that is well formed and signed with
// another key, one that is no JSON, one whose signature is that of another document and one with
// none give an error of the signature, and the parser is not called. The same document, signed
// with the key of the index, then is (ADR-067 decision 14; the first half of leg D).
func TestSearchVerifiesBeforeItParses(t *testing.T) {
	t.Parallel()
	m := newMarket(t)
	key := m.index("project", "acme/*")
	good := bytesOf(t, document("project", 1, listed("acme/connector-x", "0.1.0")))
	strict := m.l
	strict.parse = func([]byte, string, time.Time, uint64) (*index.Document, error) {
		t.Error("the parser was called on bytes that no key of the index signed")
		return nil, errors.New("parsed")
	}
	refusal := func(name, want string) {
		t.Helper()
		fs, err := m.search(strict, "")
		if err == nil || len(fs) != 0 || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, %v; want %q and nothing found", name, fs, err, want)
		}
		if es, err := os.ReadDir(filepath.Join(m.home, "index")); err != nil || len(es) != 0 {
			t.Errorf("%s: the home keeps a document: %v, %v", name, es, err)
		}
	}
	other := generate(t, t.TempDir(), "other")
	m.publish("project", other, good)
	refusal("a document that another key signed", "the signature of")
	m.publish("project", other, []byte("no document"))
	refusal("what is no JSON", "the signature of")
	m.publish("project", key, []byte("another text"))
	m.put("/project.json", good)
	refusal("the signature of another text", "the signature of")
	m.put("/project.json"+signatureSuffix, []byte("{}"))
	refusal("what is no bundle", "the signature of")
	delete(m.files, "/project.json"+signatureSuffix)
	refusal("no signature", "the signature of an index")

	m.publish("project", key, good)
	fs, err := m.search(m.l, "")
	if err != nil || len(fs) != 1 || fs[0].ID != "acme/connector-x" || fs[0].Version != "0.1.0" || fs[0].Index != "project" {
		t.Fatalf("the document that its key signed: %+v, %v", fs, err)
	}
}

// A document that verifies can still be one that no client reads: of another index, expired, or in
// another form. And what a server says is bounded.
func TestADocumentIsHeldToWhatAClientReads(t *testing.T) {
	t.Parallel()
	m := newMarket(t)
	key := m.index("project", "acme/*")
	old := document("project", 1)
	old.Expires = time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	for name, c := range map[string]struct {
		b    []byte
		want string
	}{
		"another index": {bytesOf(t, document("other", 9)), "another index"},
		"expired":       {bytesOf(t, old), "expired"},
		"another form":  {[]byte("{}"), "indexVersion"},
		"a large one":   {make([]byte, maxDocument+1), "larger than"},
	} {
		m.publish("project", key, c.b)
		if fs, err := m.search(m.l, "project"); !errors.Is(err, def.ErrRefused) || len(fs) != 0 || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, %v; want ErrRefused with %q", name, fs, err, c.want)
		}
	}
	m.publish("project", key, bytesOf(t, document("project", 1)))
	m.put("/project.json"+signatureSuffix, make([]byte, maxSignature+1))
	if _, err := m.search(m.l, ""); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("a large signature: %v", err)
	}
	delete(m.files, "/project.json")
	if _, err := m.search(m.l, ""); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("no document: %v", err)
	}
}

// The serial is judged again under the lock of the home: a document that another process accepted
// since the first judgement is not replaced by an older one.
func TestASerialThatRisesMeanwhileStays(t *testing.T) {
	m := newMarket(t)
	key := m.index("project", "acme/*")
	m.publish("project", key, bytesOf(t, document("project", 5)))
	kept, seven := filepath.Join(m.home, "index", "project.json"), bytesOf(t, document("project", 7))
	l, reads := m.l, 0
	l.parse = func(b []byte, name string, now time.Time, seen uint64) (*index.Document, error) {
		d, err := index.Read(b, name, now, seen)
		if reads++; reads == 1 {
			if err := errors.Join(os.MkdirAll(filepath.Dir(kept), 0o700), os.WriteFile(kept, seven, 0o600)); err != nil {
				t.Fatal(err)
			}
		}
		return d, err
	}
	if _, err := m.search(l, ""); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "seen 7") || reads != 2 {
		t.Errorf("a document older than the one accepted meanwhile: %v after %d looks; want ErrRefused after two", err, reads)
	}
	if b, err := os.ReadFile(kept); err != nil || string(b) != string(seven) {
		t.Errorf("the kept document is another one, %v", err)
	}
}

// A redirect leads to https, or to another path of the host asked, and nowhere else.
func TestAnIndexIsNotFetchedFromAnywhere(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "far") }))
	defer target.Close()
	var s *httptest.Server
	s = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch q.URL.Path {
		case "/far":
			http.Redirect(w, q, target.URL, http.StatusFound)
		case "/near":
			http.Redirect(w, q, "/end", http.StatusFound)
		case "/round":
			http.Redirect(w, q, "/round", http.StatusFound)
		default:
			fmt.Fprint(w, "near")
		}
	}))
	defer s.Close()
	if b, err := get(t.Context(), caller(), s.URL+"/near", 10); err != nil || string(b) != "near" {
		t.Errorf("a redirect on the host asked: %q, %v", b, err)
	}
	for _, p := range []string{"/far", "/round"} {
		if b, err := get(t.Context(), caller(), s.URL+p, 10); err == nil || !strings.Contains(err.Error(), "where no index is fetched") {
			t.Errorf("%s: %q, %v", p, b, err)
		}
	}
}

// The home remembers the serial of the last document it accepted: a lower one is refused, by a
// second process too, and the last stays. The same document again writes nothing, so it waits for
// no lock. A kept document that does not read is no reason to accept any (ADR-067 decision 14).
func TestIndexSerialIsRemembered(t *testing.T) {
	t.Parallel()
	m := newMarket(t)
	key := m.index("project", "acme/*")
	five := bytesOf(t, document("project", 5, listed("acme/connector-x", "0.2.0")))
	m.publish("project", key, five)
	if _, err := m.search(m.l, ""); err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(m.home, "index", "project.json")
	is := func(want []byte) {
		t.Helper()
		if b, err := os.ReadFile(kept); err != nil || string(b) != string(want) {
			t.Errorf("the kept document: %v, %d bytes; want %d", err, len(b), len(want))
		}
	}
	is(five)
	m.publish("project", key, bytesOf(t, document("project", 4, listed("acme/connector-x", "0.1.0"))))
	again := Library{Box: m.l.Box, LockWait: time.Second}
	if fs, err := m.search(again, ""); !errors.Is(err, def.ErrRefused) || len(fs) != 0 || !strings.Contains(err.Error(), "seen 5") || !strings.Contains(err.Error(), kept) {
		t.Errorf("a lower serial: %v, %v; want ErrRefused that names both and the kept file", fs, err)
	}
	req := def.SpecRequest{Home: m.home, Spec: "acme/connector-x"}
	if _, err := again.named(t.Context(), req, nameMode{stops: true}); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "seen 5") {
		t.Errorf("a lower serial during install: %v; want a refusal, not a fallback to the kept index", err)
	}
	req.Registries = []def.Registry{} // the server without a dialer cannot reach the index
	if got, err := again.named(t.Context(), req, nameMode{stops: true}); err != nil || got.Version != "0.2.0" {
		t.Errorf("an unreachable index: %s, %v; want the kept version 0.2.0", got.Version, err)
	}
	is(five)

	m.publish("project", key, five)
	h := Home{Dir: m.home, LockWait: time.Second}
	unlock, err := h.lock(t.Context(), "another command")
	if err != nil {
		t.Fatal(err)
	}
	busy := Library{Box: m.l.Box, LockWait: 50 * time.Millisecond}
	if fs, err := m.search(busy, ""); err != nil || len(fs) != 1 {
		t.Errorf("the same document while another command writes: %v, %v", fs, err)
	}
	six := bytesOf(t, document("project", 6))
	m.publish("project", key, six)
	if _, err := m.search(busy, ""); !errors.Is(err, def.ErrLocked) {
		t.Errorf("a new document while another command writes: %v; want ErrLocked", err)
	}
	unlock()
	if _, err := m.search(busy, ""); err != nil {
		t.Error(err)
	}
	is(six)

	if err := os.WriteFile(kept, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.search(m.l, ""); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "does not read") {
		t.Errorf("a kept document that does not read: %v", err)
	}
}

// With two indexes that may list one id the request names one, whatever the two list now; and an
// index without a pattern of the id is not asked (ADR-067 decision 14; 08 section 2.5).
func TestTwoIndexesNeedTheFlag(t *testing.T) {
	t.Parallel()
	m := newMarket(t)
	a, b := m.index("project", "acme/*", "beta/*"), m.index("site", "acme/connector-x")
	m.publish("project", a, bytesOf(t, document("project", 1, listed("acme/connector-x", "0.1.0"), listed("beta/hours", "0.3.0"))))
	m.publish("site", b, bytesOf(t, document("site", 1, listed("acme/connector-x", "0.1.0"))))
	resolve := func(spec, name string) (def.Found, error) {
		return m.l.Resolve(t.Context(), def.SpecRequest{Caller: caller(), Home: m.home, Spec: spec, Index: name})
	}
	if _, err := resolve("acme/connector-x@0.1.0", ""); !errors.Is(err, def.ErrUsage) || !strings.Contains(err.Error(), "project and site") || !strings.Contains(err.Error(), "--index") {
		t.Errorf("two indexes and no flag: %v; want ErrUsage naming both and --index", err)
	}
	_, err := m.l.Install(t.Context(), def.InstallRequest{Caller: caller(), Home: m.home, Profile: "dev", Spec: "acme/connector-x@0.1.0"})
	if !errors.Is(err, def.ErrUsage) || m.count("project")+m.count("site") != 0 {
		t.Errorf("install: %v, with %d documents fetched", err, m.count("project")+m.count("site"))
	}
	for _, name := range []string{"project", "site"} {
		if f, err := resolve("acme/connector-x@0.1.0", name); err != nil || f.Index != name {
			t.Errorf("--index %s: %+v, %v", name, f, err)
		}
	}
	if f, err := resolve("beta/hours", ""); err != nil || f.Index != "project" || f.Version != "0.3.0" {
		t.Errorf("an id of one index: %+v, %v", f, err)
	}
	for name, c := range map[string]struct {
		spec, index string
		want        error
	}{
		"an index that trust.yaml does not name":   {"beta/hours", "none", def.ErrUsage},
		"an id outside the patterns of the index":  {"beta/hours", "site", def.ErrRefused},
		"an id that no index may list":             {"gamma/x", "", def.ErrRefused},
		"no spec of an index":                      {"beta", "", def.ErrUsage},
		"a reference with --index":                 {"oci://registry.example/x@sha256:ab", "project", def.ErrUsage},
		"a version that is no semantic version":    {"beta/hours@latest", "", def.ErrUsage},
		"a version that the index does not list":   {"beta/hours@0.4.0", "", def.ErrRefused},
		"a layout by a relative path, not in form": {"./artifact", "", def.ErrUsage},
	} {
		if _, err := m.l.Inspect(t.Context(), def.SpecRequest{Caller: caller(), Home: m.home, Spec: c.spec, Index: c.index}); !errors.Is(err, c.want) {
			t.Errorf("%s: %v; want %v", name, err, c.want)
		}
	}
	if _, err := m.l.Resolve(t.Context(), def.SpecRequest{Caller: caller(), Home: t.TempDir(), Spec: "acme/x@0.1.0"}); !errors.Is(err, def.ErrUsage) || !strings.Contains(err.Error(), "names no index") {
		t.Errorf("a home with no index: %v; want ErrUsage", err)
	}
}

// A private index that does not list an id is the end of the search for it: a public index that
// may list it too, and does, is not used, with the flag or without it (00 section 3.3; ADR-067
// decision 14).
func TestAPrivateIndexNeverFallsThrough(t *testing.T) {
	t.Parallel()
	m := newMarket(t)
	private, public := m.index("private", "acme/*"), m.index("public", "acme/*")
	m.publish("private", private, bytesOf(t, document("private", 1, listed("acme/hours", "0.1.0"))))
	m.publish("public", public, bytesOf(t, document("public", 1, listed("acme/secret", "9.9.9"))))
	resolve := func(name string) (def.Found, error) {
		return m.l.Resolve(t.Context(), def.SpecRequest{Caller: caller(), Home: m.home, Spec: "acme/secret", Index: name})
	}
	if f, err := resolve("private"); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "the index private lists no acme/secret") || f.Spec != "" {
		t.Errorf("--index private: %+v, %v; want ErrRefused", f, err)
	}
	if f, err := resolve(""); !errors.Is(err, def.ErrUsage) || f.Spec != "" {
		t.Errorf("no flag: %+v, %v; want ErrUsage", f, err)
	}
	if n := m.count("public"); n != 0 {
		t.Errorf("the public index was asked %d times", n)
	}
}

// own is files at version, with what an entry of listed says of a plugin in its plugin.yaml.
func (m *market) own(version string, files map[string]string) map[string]string {
	own := map[string]string{}
	for k, v := range files {
		own[k] = strings.Replace(v, "version: 0.1.0", "version: "+version, 1)
	}
	own["plugin.yaml"] += "source: https://example.com/src\nsupport: {url: \"https://example.com/help\"}\n" +
		"integrates: [{system: x, versions: \">=1\", tested: [\"1.0\"], credential: read-only}]\n"
	return own
}

// entry is the entry of the files of own at version: the key of the publisher is that at prefix, and
// the bundle of the conformance attestation has the digest.
func (m *market) entry(version string, own map[string]string, prefix, attestation string) index.Plugin {
	m.t.Helper()
	pub, err := os.ReadFile(prefix + ".pub")
	if err != nil {
		m.t.Fatal(err)
	}
	e := listed("acme/connector-x", version)
	v := &e.Versions[0]
	e.Publisher.Keys, v.ManifestDigest = []string{string(pub)}, fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(own["plugin.yaml"])))
	v.Requires, v.Attestations = []byte(`{"definitions":{"echoers":["0.2"]}}`), []index.Attestation{{Type: attestationURI, Digest: attestation}}
	return e
}

// packed packs the pack at version, signs it with the key of the author, which the home trusts,
// pushes it and returns the entry that lists it.
func (m *market) packed(reg *ocitest.Registry, version string, files map[string]string) index.Plugin {
	m.t.Helper()
	if m.author == "" {
		m.author = generate(m.t, m.t.TempDir(), "author")
		if _, err := m.l.AddTrust(m.t.Context(), def.TrustRequest{Caller: caller(), Home: m.home, KeyFile: m.author + ".pub", IDs: []string{"acme/*"}}); err != nil {
			m.t.Fatal(err)
		}
	}
	own, out := m.own(version, files), filepath.Join(m.t.TempDir(), "artifact")
	m.box.sum.Version = version
	_, err := m.l.Pack(m.t.Context(), def.PackRequest{Caller: caller(), Dir: pluginDir(m.t, own), Out: out})
	if err == nil {
		_, err = m.l.Sign(m.t.Context(), def.SignRequest{Caller: caller(), Out: out, Key: m.author + ".key"})
	}
	var p def.Pushed
	if err == nil {
		p, err = m.l.Push(m.t.Context(), def.PushRequest{Caller: caller(), Out: out, Registry: reg.Host + "/x"})
	}
	if err != nil {
		m.t.Fatal(err)
	}
	d, _, _ := layout(m.t, out)
	var digest string
	for _, r := range layoutReferrers(m.t, out, d, signing.BundleType) {
		if r.Annotations[predicateKey] == attestationURI {
			digest = r.Layers[0].Digest.String()
		}
	}
	e := m.entry(version, own, m.author, digest)
	e.Versions[0].Artifact = p.Spec
	return e
}

// An install by <id> takes the newest version that is not taken down, locks its digest, and names
// the index in the record and to the gate. What was taken down is refused by name; a rename is
// followed and said, to an id that the index may list; and an artifact that is not what the index
// lists is refused with nothing written (ADR-067 decisions 14 and 19).
func TestInstallByIndexLocksTheDigest(t *testing.T) {
	t.Parallel()
	m, reg := newMarket(t), ocitest.New(t, ocitest.Options{})
	key := m.index("project", "acme/*")
	one, two := m.packed(reg, "0.1.0", pack), m.packed(reg, "0.2.0", pack)
	other := one
	other.Versions = slices.Clone(one.Versions)
	other.Versions[0].ManifestDigest = "sha256:" + strings.Repeat("0", 64) // at the right artifact
	m.publish("project", key, bytesOf(t, document("project", 1, other)))
	if ch, err := m.l.Install(t.Context(), def.InstallRequest{Caller: caller(), Home: m.home, Profile: "dev", Spec: "acme/connector-x"}); !errors.Is(err, def.ErrRefused) ||
		!strings.Contains(err.Error(), other.Versions[0].ManifestDigest) || !strings.Contains(err.Error(), one.Versions[0].ManifestDigest) || len(ch.Written) != 0 {
		t.Errorf("an entry with the digest of another plugin.yaml: %+v, %v; want a refusal with both digests", ch, err)
	}
	three := listed("acme/connector-x", "0.3.0").Versions[0]
	three.Yanked = "it drops alerts"
	e := two
	e.Versions = []index.Release{three, two.Versions[0], one.Versions[0]}
	old := listed("acme/logs")
	old.RenamedTo = "acme/connector-x"
	away := listed("acme/away")
	away.RenamedTo = "beta/connector-x"
	wrong := listed("acme/wrong", "0.1.0")
	wrong.Versions[0].Artifact = one.Versions[0].Artifact
	m.publish("project", key, bytesOf(t, document("project", 2, e, old, away, wrong, listed("beta/connector-x", "0.1.0"))))
	install := func(spec string) (def.Change, error) {
		return m.l.Install(t.Context(), def.InstallRequest{Caller: caller(), Home: m.home, Profile: "dev", Spec: spec})
	}
	for spec, want := range map[string]string{
		"acme/connector-x@0.3.0": "it drops alerts",
		"acme/away":              "renamed to beta/connector-x",
		"acme/wrong@0.1.0":       "the index project lists acme/wrong@0.1.0",
	} {
		if _, err := install(spec); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v; want ErrRefused with %q", spec, err, want)
		}
	}
	if fs, err := m.search(m.l, ""); err != nil || len(fs) != 4 || fs[0].ID != "acme/away" || fs[0].Version != "" || fs[1].Version != "0.2.0" || fs[1].Spec != two.Versions[0].Artifact {
		t.Errorf("search beside a pattern: %+v, %v", fs, err)
	}

	ch, err := install("acme/logs")
	if err != nil {
		t.Fatal(err)
	}
	if notes := strings.Join(ch.Notes, "\n"); !strings.Contains(notes, "acme/logs was renamed to acme/connector-x") || !strings.Contains(notes, two.Versions[0].Artifact) {
		t.Errorf("notes %q; want the rename and the artifact", notes)
	}
	_, digest, _ := strings.Cut(two.Versions[0].Artifact, "@")
	h, err := m.l.Home(t.Context(), def.HomeRequest{Home: m.home, Profile: "dev"})
	if err != nil || len(h.Locked) != 1 || h.Locked[0].ID != "acme/connector-x" || h.Locked[0].Digest != digest {
		t.Errorf("the lock %+v, %v; want acme/connector-x at %s", h.Locked, err, digest)
	}
	if len(h.Records) != 1 || h.Records[0].Digest != digest || h.Records[0].Index != "project" {
		t.Errorf("the records %+v; want one of the index project", h.Records)
	}
	if g := m.box.gates[len(m.box.gates)-1]; g.Entry != "plugin install" || g.Index != "project" {
		t.Errorf("the gate was asked for %s with the index %q", g.Entry, g.Index)
	}
	var said strings.Builder
	c := caller()
	c.Progress = &said
	in, err := m.l.Inspect(t.Context(), def.SpecRequest{Caller: c, Home: m.home, Spec: "acme/connector-x@0.1.0"})
	if err != nil || in.Version != "0.1.0" || !strings.Contains(said.String(), "the index project lists acme/connector-x@0.1.0") {
		t.Errorf("inspect of a listed version: %+v, %v, saying %q", in, err, said.String())
	}
	said.Reset()
	if sayVia(c, def.Found{Index: "project", ID: "acme/x", Version: "0.1.0", Spec: "oci://r.example/x\x1b[2K@sha256:ab"}); strings.Contains(said.String(), "\x1b") || !strings.Contains(said.String(), `r.example/x\x1b[2K`) {
		t.Errorf("a reference with a control character is said as %q", said.String())
	}
	v, err := m.l.Verify(t.Context(), def.SpecRequest{Caller: caller(), Home: m.home, Spec: "acme/connector-x@0.2.0"})
	if err != nil || v.Digest != digest {
		t.Errorf("verify of a listed version: %+v, %v", v, err)
	}
}

type trustBox struct {
	launch.Toolbox
	renders []launch.RenderRequest
}

func (b *trustBox) Render(ctx context.Context, r launch.RenderRequest) (launch.Rendered, error) {
	b.renders = append(b.renders, r)
	return b.Toolbox.Render(ctx, r)
}

func TestHomeInspectInstallAndSearchUseOnlyTheExplicitTrustFile(t *testing.T) {
	t.Parallel()
	m, reg := newMarket(t), ocitest.New(t, ocitest.Options{})
	key, e := m.index("project", "acme/*"), m.packed(reg, "0.1.0", pack)
	m.publish("project", key, bytesOf(t, document("project", 1, e)))
	home, box := Home{Dir: m.home}, &trustBox{Toolbox: m.l.Box}
	m.l.Box = box
	root, explicit := home.path("trust.yaml"), filepath.Join(t.TempDir(), "operator.yaml")
	policy, err := os.ReadFile(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.WriteFile(explicit, policy, 0o600), os.WriteFile(root, []byte("distributions: []\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	c := caller()
	c.Trust = explicit
	ctx := t.Context()
	homeRequest := def.HomeRequest{Caller: c, Home: home.Dir}
	specRequest := def.SpecRequest{Caller: c, Home: home.Dir, Spec: "acme/connector-x"}
	directRequest := def.SpecRequest{Caller: c, Home: home.Dir, Spec: e.Versions[0].Artifact}
	searchRequest := def.SearchRequest{Caller: c, Home: home.Dir}
	installRequest := def.InstallRequest{Caller: c, Home: home.Dir, Profile: "dev", Spec: specRequest.Spec}
	directInstall := installRequest
	directInstall.Spec = directRequest.Spec
	if got, err := m.l.Home(ctx, homeRequest); err != nil || len(got.Signers) != 1 || len(got.Indexes) != 1 ||
		got.Indexes[0].Name != "project" || !slices.Equal(got.Distributions, []string{def.Release}) {
		t.Errorf("Home: %+v, %v; want the explicit signer, index and default distribution root", got, err)
	}
	if got, err := m.l.Search(ctx, searchRequest); err != nil || len(got) != 1 || got[0].ID != specRequest.Spec {
		t.Errorf("Search: %+v, %v", got, err)
	}
	if got, err := m.l.Inspect(ctx, specRequest); err != nil || got.ID != specRequest.Spec {
		t.Errorf("Inspect: %+v, %v", got, err)
	}
	if got, err := m.l.Inspect(ctx, directRequest); err != nil || got.ID != specRequest.Spec {
		t.Errorf("Inspect by OCI: %+v, %v", got, err)
	}
	if got, err := m.l.Install(ctx, installRequest); err != nil || got.Artifact.ID != specRequest.Spec || len(got.Written) == 0 {
		t.Fatalf("Install: %+v, %v", got, err)
	}
	if len(box.renders) == 0 || box.renders[len(box.renders)-1].Trust != explicit || len(m.box.gates) == 0 || m.box.gates[len(m.box.gates)-1].Trust != explicit {
		t.Errorf("install did not give the explicit trust file to the render and gate")
	}
	// Even a home that trusts the same key and index is no fallback if the explicit file stops reading.
	if err := errors.Join(os.WriteFile(root, policy, 0o600), os.WriteFile(explicit, []byte("additions: unknown\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.l.Home(ctx, homeRequest); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), explicit) {
		t.Errorf("Home with malformed trust: %v; want refusal naming %s", err, explicit)
	}
	if err := os.Remove(explicit); err != nil {
		t.Fatal(err)
	}
	for name, ask := range map[string]func() error{
		"Home":           func() error { _, err := m.l.Home(ctx, homeRequest); return err },
		"Search":         func() error { _, err := m.l.Search(ctx, searchRequest); return err },
		"Inspect":        func() error { _, err := m.l.Inspect(ctx, specRequest); return err },
		"Inspect by OCI": func() error { _, err := m.l.Inspect(ctx, directRequest); return err },
		"Install":        func() error { _, err := m.l.Install(ctx, installRequest); return err },
		"Install by OCI": func() error { _, err := m.l.Install(ctx, directInstall); return err },
	} {
		if err := ask(); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), explicit) {
			t.Errorf("%s: %v; want refusal naming %s", name, err, explicit)
		}
	}
}

// An index may have the name of a word that YAML reads as no text, and the record of what came through
// it names it still.
func TestAnIndexMayHaveAnyName(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"true", "null", "project"} {
		m, reg := newMarket(t), ocitest.New(t, ocitest.Options{})
		e := m.packed(reg, "0.1.0", pack)
		m.publish(name, m.index(name, "acme/*"), bytesOf(t, document(name, 1, e)))
		if _, err := m.l.Install(t.Context(), def.InstallRequest{Caller: caller(), Home: m.home, Profile: "dev", Spec: "acme/connector-x"}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		records, _ := filepath.Glob(filepath.Join(m.home, "verified", "*", "record.yaml"))
		if len(records) != 1 {
			t.Fatalf("the records %q", records)
		}
		b, err := os.ReadFile(records[0])
		var rec map[string]any
		if err = errors.Join(err, yaml.Unmarshal(b, &rec)); err != nil || rec["index"] != name {
			t.Errorf("the record of an install by the index %s names %#v, %v", name, rec["index"], err)
		}
	}
}

// What trust.yaml requires of an index, its artifacts carry, verified with the key of their
// signer: install and verify by its name refuse one without it, and one that nobody signed, whose
// statement vouches for nothing. By its reference the same artifact passes (ADR-067 decision 18).
func TestAnIndexRequiresAttestations(t *testing.T) {
	t.Parallel()
	for name, types := range map[string][]string{"a review": {reviewType}, "the suites, of what nobody signed": {attestationURI}} {
		m, reg := newMarket(t), ocitest.New(t, ocitest.Options{})
		key := generate(t, t.TempDir(), "index")
		if _, err := m.l.AddIndex(t.Context(), def.IndexRequest{Caller: caller(), Home: m.home, Name: "project", URL: m.url + "/project.json", KeyFile: key + ".pub",
			IDs: []string{"acme/*"}, RequireAttestations: types}); err != nil {
			t.Fatal(err)
		}
		e := listed("acme/connector-x", "0.1.0")
		if types[0] == reviewType {
			e = m.packed(reg, "0.1.0", pack)
		} else {
			out, file := filepath.Join(t.TempDir(), "artifact"), filepath.Join(m.home, "trust.yaml")
			_, err := m.l.Pack(t.Context(), def.PackRequest{Caller: caller(), Dir: pluginDir(t, pack), Out: out})
			var p def.Pushed
			if err == nil {
				p, err = m.l.Push(t.Context(), def.PushRequest{Caller: caller(), Out: out, Registry: reg.Host + "/x"})
			}
			b, rerr := os.ReadFile(file)
			if err = errors.Join(err, rerr, os.WriteFile(file, append(b, "allowUnsigned: [acme/connector-x]\n"...), 0o600)); err != nil {
				t.Fatal(err)
			}
			e.Versions[0].Artifact, e.Versions[0].ManifestDigest = p.Spec, fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(pack["plugin.yaml"])))
		}
		m.publish("project", key, bytesOf(t, document("project", 1, e)))
		_, verr := m.l.Verify(t.Context(), def.SpecRequest{Caller: caller(), Home: m.home, Spec: "acme/connector-x@0.1.0"})
		_, ierr := m.l.Install(t.Context(), def.InstallRequest{Caller: caller(), Home: m.home, Profile: "dev", Spec: "acme/connector-x@0.1.0"})
		for _, err := range []error{verr, ierr} {
			if !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "check 5: ") || !strings.Contains(err.Error(), "the index project") {
				t.Errorf("%s: %v; want check 5 naming the index", name, err)
			}
		}
		person := caller()
		person.Person = true // whoever comes through the manager has no way around it (ADR-073 decision 7)
		if _, err := m.l.Install(t.Context(), def.InstallRequest{Caller: person, Home: m.home, Profile: "dev", Spec: e.Versions[0].Artifact}); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "check 5: ") {
			t.Errorf("%s: by its reference, from a page: %v; want check 5", name, err)
		}
		if _, err := m.l.Install(t.Context(), def.InstallRequest{Caller: caller(), Home: m.home, Profile: "dev", Spec: e.Versions[0].Artifact}); err != nil {
			t.Errorf("%s: by its reference: %v", name, err)
		}
	}
}

// index add appends one entry and keeps the rest of trust.yaml as the operator wrote it; what no
// reader of the file takes is refused and writes nothing, and the word release needs no key file
// (ADR-067 decision 17).
func TestAddIndexKeepsTheFile(t *testing.T) {
	m := newMarket(t)
	pub, _ := os.ReadFile(generate(t, t.TempDir(), "acme") + ".pub")
	file := filepath.Join(m.home, "trust.yaml")
	if err := os.MkdirAll(m.home, 0o700); err != nil || os.WriteFile(file, []byte(siteTrust(string(pub))), 0o600) != nil {
		t.Fatal(err)
	}
	key := generate(t, t.TempDir(), "index")
	good := def.IndexRequest{Caller: caller(), Home: m.home, Name: "true", URL: "https://plugins.example.org/index.json", KeyFile: key + ".pub",
		IDs: []string{"beta/x", "acme/*", "beta/x"}, RequireAttestations: []string{reviewType}}
	ch, err := m.l.AddIndex(t.Context(), good)
	if err != nil || ch.Outcome != def.NotRunning || !slices.Equal(ch.Written, []string{file}) {
		t.Fatalf("index add: %+v, %v", ch, err)
	}
	release := good
	release.Name, release.KeyFile, release.IDs, release.RequireAttestations = "ours", def.Release, []string{"contrib/*", "aiops/*"}, nil
	if _, err := m.l.AddIndex(t.Context(), release); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(file)
	h, err := m.l.Home(t.Context(), def.HomeRequest{Home: m.home})
	if err != nil || len(h.Indexes) != 4 || !strings.Contains(string(b), "# reviewed each quarter") || len(h.Signers) != 1 {
		t.Fatalf("the home %+v, %v, with\n%s", h, err, b)
	}
	if x := h.Indexes[2]; x.Name != "true" || x.URL != good.URL || len(x.KeyID) != 44 || !slices.Equal(x.IDs, []string{"acme/*", "beta/x"}) || !slices.Equal(x.RequireAttestations, []string{reviewType}) {
		t.Errorf("the entry %+v", x)
	}
	if x := h.Indexes[3]; x.KeyID != def.Release || !slices.Equal(x.IDs, []string{"aiops/*", "contrib/*"}) {
		t.Errorf("the entry of the release key %+v", x)
	}
	for name, change := range map[string]func(*def.IndexRequest){
		"a name that is there":        func(r *def.IndexRequest) { r.Name = "project" },
		"no name":                     func(r *def.IndexRequest) { r.Name = "" },
		"http beyond the loopback":    func(r *def.IndexRequest) { r.URL = "http://plugins.example.org/index.json" },
		"a url with a user":           func(r *def.IndexRequest) { r.URL = "https://me:pw@plugins.example.org/index.json" },
		"a url with a query":          func(r *def.IndexRequest) { r.URL += "?a=b" },
		"no ids":                      func(r *def.IndexRequest) { r.IDs = nil },
		"every id":                    func(r *def.IndexRequest) { r.IDs = []string{"*"} },
		"a reserved owner":            func(r *def.IndexRequest) { r.IDs = []string{"contrib/*"} },
		"an attestation that is none": func(r *def.IndexRequest) { r.RequireAttestations = []string{"review"} },
		"a private key":               func(r *def.IndexRequest) { r.KeyFile = key + ".key" },
	} {
		r := good
		r.Name = "new"
		change(&r)
		if _, err := m.l.AddIndex(t.Context(), r); !errors.Is(err, def.ErrRefused) {
			t.Errorf("%s: %v; want ErrRefused", name, err)
		}
		if now, _ := os.ReadFile(file); string(now) != string(b) {
			t.Fatalf("%s changed trust.yaml", name)
		}
	}
	good.KeyFile = "index.pub"
	if _, err := m.l.AddIndex(t.Context(), good); !errors.Is(err, def.ErrUsage) {
		t.Errorf("a relative key file: %v; want ErrUsage", err)
	}
}

// The word release stands for the key that a release binary carries: such an index is read by a
// release binary alone (ADR-067 decision 17).
func TestTheReleaseKeySignsTheProjectIndex(t *testing.T) {
	m := newMarket(t)
	key := generate(t, t.TempDir(), "release")
	if _, err := m.l.AddIndex(t.Context(), def.IndexRequest{Caller: caller(), Home: m.home, Name: "project", URL: m.url + "/project.json", KeyFile: def.Release, IDs: []string{"contrib/*"}}); err != nil {
		t.Fatal(err)
	}
	m.publish("project", key, bytesOf(t, document("project", 1, listed("contrib/runbooks", "0.1.0"))))
	if _, err := m.search(m.l, ""); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "no release key") || m.count("project") != 0 {
		t.Errorf("a binary with no release key: %v", err)
	}
	pub, _ := os.ReadFile(key + ".pub")
	l := m.l
	l.Box = indexBox{installBox{m.box}, pub}
	if fs, err := m.search(l, ""); err != nil || len(fs) != 1 {
		t.Errorf("a release binary: %v, %v", fs, err)
	}
	doc := filepath.Join(t.TempDir(), "index.json")
	for p, b := range map[string][]byte{doc: m.files["/project.json"], doc + signatureSuffix: m.files["/project.json"+signatureSuffix]} {
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if i, err := l.VerifyIndex(t.Context(), def.VerifyIndexRequest{Caller: caller(), Document: doc, Key: def.Release}); err != nil || i.Plugins != 1 {
		t.Errorf("index verify with the release key: %+v, %v", i, err)
	}
}

// yamlEntry is the file of the entry p, whose JSON is YAML.
func yamlEntry(t testing.TB, p index.Plugin) string {
	t.Helper()
	for i := range p.Versions {
		p.Versions[i].Compat = nil
	}
	b := bytesOf(t, document("x", 1, p))
	_, rest, _ := strings.Cut(string(b), `"plugins": [`)
	return strings.ReplaceAll(rest[:strings.LastIndex(rest, "]")], `"compat": null,`, "")
}

// index compose follows the document before it, which it verifies and takes expired, reads the
// artifact of each new version and gates the newest one against each release. A denial is compat
// incompatible and a warning; what the artifact shows is a finding, and a finding writes nothing.
// --check writes nothing at all (ADR-067 decisions 15 and 16; 08 section 2.5).
func TestComposeIndexReadsTheArtifacts(t *testing.T) {
	t.Parallel()
	m, reg := newMarket(t), ocitest.New(t, ocitest.Options{})
	key := generate(t, t.TempDir(), "index")
	repo, dir := t.TempDir(), t.TempDir()
	out, release := filepath.Join(dir, "index.json"), filepath.Join(dir, "dist.yaml")
	entry := "plugins/acme/connector-x.yaml"
	good := m.packed(reg, "0.1.0", pack)
	write := func(p index.Plugin) {
		writeTree(t, repo, map[string]string{"index.yaml": "{name: project, lifetime: 24h}\n", entry: yamlEntry(t, p)})
	}
	if err := os.WriteFile(release, []byte("distVersion: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	compose := func(change func(*def.ComposeIndexRequest)) (def.ComposedIndex, error) {
		r := def.ComposeIndexRequest{Caller: caller(), Dir: repo, Out: out, Against: []def.IndexRelease{{Version: "0.1.0", Manifest: release}}}
		if change != nil {
			change(&r)
		}
		return m.l.ComposeIndex(t.Context(), r)
	}
	write(good)
	if c, err := compose(func(r *def.ComposeIndexRequest) { r.Check, r.Out = true, "" }); err != nil || c.Index.Serial != 1 || c.Index.Plugins != 1 || len(c.Paths) != 0 {
		t.Fatalf("--check: %+v, %v", c, err)
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("--check wrote the document: %v", err)
	}
	c, err := compose(nil)
	if err != nil || !slices.Equal(c.Paths, []string{out}) || c.Index.Name != "project" {
		t.Fatalf("compose: %+v, %v", c, err)
	}
	read := func() *index.Document {
		t.Helper()
		b, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		d, err := index.Read(b, "project", time.Time{}, 0)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if got := read().Plugins[0].Versions[0].Compat; len(got) != 1 || got[0].Release != "0.1.0" || got[0].Status != index.GatePassed {
		t.Errorf("compat %+v; want gate-passed on 0.1.0", got)
	}
	if _, err := compose(nil); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "refuse a serial that starts again") {
		t.Errorf("a second compose that names no document before it: %v", err)
	}
	if _, err := compose(func(r *def.ComposeIndexRequest) { r.Previous, r.Key = out, key+".pub" }); !errors.Is(err, def.ErrRefused) {
		t.Errorf("a document before it that nobody signed: %v", err)
	}

	// The document before it has expired, and is served.
	d := read()
	d.Serial, d.Expires = 7, time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	first := bytesOf(t, d)
	m.publish("project", key, first)
	served := func(r *def.ComposeIndexRequest) { r.Previous, r.Key = m.url+"/project.json", key+".pub" }
	two := m.packed(reg, "0.2.0", pack)
	two.Versions = append(two.Versions, good.Versions...)
	write(two)
	m.box.deny = []launch.Clause{{Check: 2, Clause: "definition", Outcome: launch.OutcomeDeny, Reason: "echoers 0.2 is not served"}}
	later := []def.IndexRelease{{Version: "0.2.0", Manifest: release}}
	c, err = compose(func(r *def.ComposeIndexRequest) { served(r); r.Against = later })
	if !errors.Is(err, def.ErrRefused) || len(c.Findings) != 1 || c.Findings[0].Warning || c.Findings[0].Check != checkGate {
		t.Fatalf("a new version that no release admits: %+v, %v", c, err)
	}
	m.box.deny = nil
	if c, err = compose(served); err != nil || c.Index.Serial != 8 || len(c.Findings) != 0 {
		t.Fatalf("a compose after the document before: %+v, %v", c, err)
	}
	listing := bytesOf(t, read())
	m.publish("project", key, listing)
	m.box.deny = []launch.Clause{{Check: 2, Clause: "definition", Outcome: launch.OutcomeDeny, Reason: "echoers 0.2 is not served"}}
	c, err = compose(func(r *def.ComposeIndexRequest) { served(r); r.Against = later })
	m.box.deny = nil
	if err != nil || c.Index.Serial != 9 || len(c.Findings) != 1 || !c.Findings[0].Warning || c.Findings[0].File != entry || !strings.Contains(c.Findings[0].Text, "check 2 definition: echoers 0.2 is not served") {
		t.Fatalf("a compose on the next release: %+v, %v", c, err)
	}
	vs := read().Plugins[0].Versions
	if len(vs) != 2 || len(vs[0].Compat) != 2 || vs[0].Compat[0].Release != "0.2.0" || vs[0].Compat[0].Status != index.Incompatible || vs[0].Compat[1].Status != index.GatePassed {
		t.Errorf("the newest version: %+v", vs)
	} else if len(vs[1].Compat) != 1 || vs[1].Compat[0].Status != index.GatePassed {
		t.Errorf("the version before keeps its compat: %+v", vs[1].Compat)
	}
	m.publish("project", key, first)
	before, _ := os.ReadFile(out)

	// What a new artifact shows.
	marked := map[string]string{"content/acmemark/a.yaml": "a: b\n", "content/plugin.json": "{}\n"}
	for k, v := range pack {
		marked[k] = v
	}
	bad := m.packed(reg, "0.3.0", marked)
	bad.Versions = append(bad.Versions, good.Versions...)
	write(bad)
	c, err = compose(served)
	if !errors.Is(err, def.ErrRefused) || !slices.ContainsFunc(c.Findings, func(f launch.Diagnostic) bool { return f.Check == index.RuleDashboard && !f.Warning }) ||
		!slices.ContainsFunc(c.Findings, func(f launch.Diagnostic) bool { return f.Check == index.RuleMark && f.Warning }) || c.Index.Name != "" {
		t.Errorf("content paths that no index lists: %+v, %v", c, err)
	}
	// A new version of an entry that is renamed is read too, though the id that it leads to lists one
	// of its number.
	d = document("project", 9, func() index.Plugin { p := listed("acme/logs"); p.RenamedTo = "acme/connector-x"; return p }(), good)
	m.publish("project", key, bytesOf(t, d))
	late := listed("acme/logs", "0.1.0")
	late.RenamedTo = "acme/connector-x"
	writeTree(t, repo, map[string]string{entry: yamlEntry(t, good), "plugins/acme/logs.yaml": yamlEntry(t, late)})
	if c, err = compose(served); !errors.Is(err, def.ErrRefused) ||
		!slices.ContainsFunc(c.Findings, func(f launch.Diagnostic) bool { return f.Check == "artifact" && f.File == "plugins/acme/logs.yaml" }) {
		t.Errorf("a new version of a renamed entry, whose artifact is not there: %+v, %v", c, err)
	}
	if err := os.Remove(filepath.Join(repo, "plugins", "acme", "logs.yaml")); err != nil {
		t.Fatal(err)
	}
	m.publish("project", key, first)
	other := two
	other.Versions = slices.Clone(two.Versions)
	other.Versions[0].Artifact = bad.Versions[0].Artifact
	write(other)
	c, err = compose(served)
	if !errors.Is(err, def.ErrRefused) || !finds(c.Findings, "artifact", "the artifact is acme/connector-x@0.3.0", false) {
		t.Errorf("an artifact that is not that of the entry: %+v, %v", c, err)
	}
	if now, _ := os.ReadFile(out); string(now) != string(before) {
		t.Error("a refused compose wrote the document")
	}
}

// index sign signs what a client reads and nothing else, and index verify reads what it signed: on
// disk and served, by the name asked for, and not with another key.
func TestSignAndVerifyIndex(t *testing.T) {
	t.Parallel()
	m := newMarket(t)
	key, other := generate(t, t.TempDir(), "index"), generate(t, t.TempDir(), "other")
	doc := filepath.Join(t.TempDir(), "index.json")
	sign := func(b []byte) error {
		if err := os.WriteFile(doc, b, 0o600); err != nil {
			t.Fatal(err)
		}
		w, err := m.l.SignIndex(t.Context(), def.SignIndexRequest{Caller: caller(), Document: doc, Key: key + ".key"})
		if err == nil && !slices.Equal(w.Paths, []string{doc + signatureSuffix}) {
			t.Errorf("index sign wrote %v", w.Paths)
		}
		return err
	}
	if err := sign([]byte("{}")); !errors.Is(err, def.ErrRefused) {
		t.Errorf("a document that no client reads: %v; want ErrRefused", err)
	}
	b := bytesOf(t, document("project", 3, listed("acme/x", "0.1.0")))
	if err := sign(b); err != nil {
		t.Fatal(err)
	}
	m.publish("project", key, b)
	verify := func(where, name, key string) (def.IndexInfo, error) {
		return m.l.VerifyIndex(t.Context(), def.VerifyIndexRequest{Caller: caller(), Document: where, Key: key + ".pub", Name: name})
	}
	for _, where := range []string{doc, m.url + "/project.json"} {
		if i, err := verify(where, "project", key); err != nil || i.Serial != 3 || i.Plugins != 1 || i.Name != "project" {
			t.Errorf("%s: %+v, %v", where, i, err)
		}
	}
	if _, err := verify(doc, "", other); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "the signature of") {
		t.Errorf("another key: %v", err)
	}
	if _, err := verify(doc, "site", key); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "another index") {
		t.Errorf("another name: %v", err)
	}
	for _, where := range []string{"index.json", "http://plugins.example.org/index.json"} {
		if _, err := verify(where, "", key); !errors.Is(err, def.ErrUsage) {
			t.Errorf("%s: %v; want ErrUsage", where, err)
		}
	}
}
