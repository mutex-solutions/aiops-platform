// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// The cases of the index commands (0.8; ADR-061 decision 88; ADR-067 decisions 14 to 19).
const (
	caseIndexAdd      = "operations.O60 index add appends an entry, and each refused form writes nothing"
	caseIndexCompose  = "operations.O61 index compose follows the document before it, and a finding or --check writes nothing"
	caseIndexVerifies = "operations.O62 plugin search refuses a document that the key of the index did not sign, and one of a lower serial"
	caseIndexTwo      = "operations.O63 an id that two indexes may list needs the name of one, and none falls through to the other"
	caseIndexInstall  = "operations.O64 plugin install through an index locks the digest that it lists and records its name"
	caseIndexTakedown = "operations.O65 a version that was taken down is skipped, and refused by name, and a rename is followed"
	caseIndexVerify   = "operations.O66 index sign and index verify hold a document to its key and its name"
)

// publisherKey is a public key for an entry of the suite whose publisher signed nothing, and for a
// provider that writes no key file, whose private half nobody has.
const publisherKey = "-----BEGIN PUBLIC KEY-----\nMFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEDPUA/g3IPqH6QTcfQ0jRwcMFM0tN\n7yQPBey7pje6bz/JcApeDVyUU/8pRp2KZLPoQlYINAMey7QYvuqN7/5CSg==\n-----END PUBLIC KEY-----\n"

// market is a user with an index: its repository, whose files are JSON, which is YAML, its
// document and the public key of its CI.
type market struct {
	*user
	name, repo, doc, key string
}

func (u *user) market(name string) *market {
	u.t.Helper()
	return &market{user: u, name: name, repo: u.sub(name), doc: filepath.Join(u.s.Dir, name+".json"), key: u.key("index-" + name)}
}

func (u *user) sub(name string) string {
	u.t.Helper()
	p := filepath.Join(u.s.Dir, name)
	if err := os.MkdirAll(p, 0o755); err != nil {
		u.t.Fatal(err)
	}
	return p
}

func (m *market) write(rel string, v any) {
	m.t.Helper()
	b, err := json.Marshal(v)
	p := filepath.Join(m.repo, filepath.FromSlash(rel))
	if err = errors.Join(err, os.MkdirAll(filepath.Dir(p), 0o755)); err == nil {
		err = os.WriteFile(p, b, 0o644)
	}
	if err != nil {
		m.t.Fatal(err)
	}
}

// version is a version of an entry whose artifact spec holds the plugin.yaml of Pack.
func (u *user) version(v, spec, yanked string) map[string]any {
	out := map[string]any{"version": v, "artifact": spec, "manifestDigest": fmt.Sprintf("sha256:%x", sha256.Sum256(Pack["plugin.yaml"])), "runtimes": []string{},
		"license": "Apache-2.0", "requires": map[string]any{"definitions": map[string]any{}}, "attestations": []any{map[string]string{"type": operations.AttestationType, "digest": u.s.Attestation(spec)}},
		"integrates": []any{map[string]any{"system": "x", "versions": ">=1", "tested": []string{"1.0"}, "credential": "read-only"}}}
	if yanked != "" {
		out["yanked"] = yanked
	}
	return out
}

// entry is the entry of id, whose publisher has the key of signedPack.
func (u *user) entry(id, renamedTo string, versions ...any) map[string]any {
	key := publisherKey
	if b, err := os.ReadFile(filepath.Join(u.s.Dir, "author.pub")); err == nil {
		key = string(b)
	}
	owner, _, _ := strings.Cut(id, "/")
	out := map[string]any{"id": id, "publisher": map[string]any{"id": owner, "keys": []string{key}}, "title": "Acme connector for X",
		"source": "https://example.com/src", "support": map[string]string{"url": "https://example.com/help"}, "versions": append([]any{}, versions...)}
	if renamedTo != "" {
		out["renamedTo"] = renamedTo
	}
	return out
}

// entries writes index.yaml and each entry in the file of its id.
func (m *market) entries(es ...map[string]any) {
	m.t.Helper()
	m.write("index.yaml", map[string]any{"name": m.name, "lifetime": "24h"})
	for _, e := range es {
		m.write("plugins/"+e["id"].(string)+".yaml", e)
	}
}

func (m *market) compose(change func(*operations.ComposeIndexRequest)) (operations.ComposedIndex, error) {
	r := operations.ComposeIndexRequest{Caller: m.caller(), Dir: m.repo, Out: m.doc}
	if change != nil {
		change(&r)
	}
	return m.ops.ComposeIndex(m.t.Context(), r)
}

// publish composes the entries into the document, after the one that is there where after is true,
// signs it and serves it, and returns its URL.
func (m *market) publish(after bool) string {
	m.t.Helper()
	if _, err := m.compose(func(r *operations.ComposeIndexRequest) {
		if after {
			r.Previous, r.Key = m.doc, m.key
		}
	}); err != nil {
		m.t.Fatal(err)
	}
	m.sign(m.doc, m.key)
	return m.s.Serve(m.name, m.doc)
}

func (u *user) sign(doc, pub string) {
	u.t.Helper()
	w, err := u.ops.SignIndex(u.t.Context(), operations.SignIndexRequest{Caller: u.caller(), Document: doc, Key: private(pub)})
	if err != nil || len(w.Paths) != 1 || !strings.HasPrefix(w.Paths[0], doc+".") {
		u.t.Fatalf("index sign = %v, %v", w, err)
	}
}

func (m *market) add(url string, ids ...string) {
	m.t.Helper()
	if _, err := m.ops.AddIndex(m.t.Context(), operations.IndexRequest{Caller: m.caller(), Home: m.s.Home, Name: m.name, URL: url, KeyFile: m.key, IDs: ids}); err != nil {
		m.t.Fatal(err)
	}
}

func (u *user) search(index, query string) ([]operations.Found, error) {
	return u.ops.Search(u.t.Context(), operations.SearchRequest{Caller: u.caller(), Home: u.s.Home, Index: index, Query: query})
}

// pushed is the pack of the suite, signed by a signer of the home, in the registry: its spec.
func (u *user) pushed() string {
	u.t.Helper()
	p, err := u.ops.Push(u.t.Context(), operations.PushRequest{Caller: u.caller(), Out: u.signedPack(), Registry: u.s.Registry + "/x"})
	if err != nil {
		u.t.Fatal(err)
	}
	return p.Spec
}

func indexAdd(t *testing.T, mount Mount) {
	u := use(t, mount, Setup{})
	key := u.key("index")
	good := operations.IndexRequest{Caller: u.caller(), Home: u.s.Home, Name: "project", URL: "https://plugins.example.org/index.json", KeyFile: key,
		IDs: []string{"beta/x", "acme/*", "beta/x"}, RequireAttestations: []string{operations.AttestationType}}
	ch, err := u.ops.AddIndex(t.Context(), good)
	if err != nil || ch.Outcome != operations.NotRunning || !slices.Contains(ch.Written, filepath.Join(u.s.Home, "trust.yaml")) {
		t.Fatalf("index add = %+v, %v; want trust.yaml written and the outcome not-running", ch, err)
	}
	ours := good
	ours.Name, ours.KeyFile, ours.IDs, ours.RequireAttestations = "ours", operations.Release, []string{"contrib/*"}, nil
	if _, err := u.ops.AddIndex(t.Context(), ours); err != nil {
		t.Fatal(err)
	}
	before := u.home().Indexes
	if len(before) != 2 || before[0].Name != "project" || len(before[0].KeyID) != 44 || !slices.Equal(before[0].IDs, []string{"acme/*", "beta/x"}) || before[1].KeyID != operations.Release {
		t.Fatalf("indexes %+v; want project with its key id and the set of its ids, then ours with the release key", before)
	}
	for why, change := range map[string]func(*operations.IndexRequest){
		"a name that is there":     func(r *operations.IndexRequest) { r.Name = "project" },
		"a name that is none":      func(r *operations.IndexRequest) { r.Name = "Project" },
		"http beyond the loopback": func(r *operations.IndexRequest) { r.URL = "http://plugins.example.org/index.json" },
		"a url with a query":       func(r *operations.IndexRequest) { r.URL += "?a=b" },
		"no ids":                   func(r *operations.IndexRequest) { r.IDs = nil },
		"a bare wildcard":          func(r *operations.IndexRequest) { r.IDs = []string{"*"} },
		"a reserved owner":         func(r *operations.IndexRequest) { r.IDs = []string{"aiops/*"} },
		"no predicate type":        func(r *operations.IndexRequest) { r.RequireAttestations = []string{"review"} },
	} {
		r := good
		r.Name = "new"
		change(&r)
		if _, err := u.ops.AddIndex(t.Context(), r); !errors.Is(err, operations.ErrRefused) {
			t.Errorf("%s: %v, want ErrRefused", why, err)
		}
		if after := u.home().Indexes; len(after) != 2 {
			t.Errorf("%s changed the indexes: %+v", why, after)
		}
	}
	good.KeyFile = "index.pub"
	if _, err := u.ops.AddIndex(t.Context(), good); !errors.Is(err, operations.ErrUsage) {
		t.Errorf("a relative key file: %v, want ErrUsage", err)
	}
}

func indexCompose(t *testing.T, mount Mount) {
	u := use(t, mount, Setup{})
	m := u.market("project")
	spec := u.pushed()
	m.entries(u.entry("acme/connector-x", "", u.version("0.1.0", spec, "")))
	if c, err := m.compose(func(r *operations.ComposeIndexRequest) { r.Check, r.Out = true, "" }); err != nil || c.Index.Serial != 1 || c.Index.Plugins != 1 || len(c.Paths) != 0 {
		t.Fatalf("--check = %+v, %v; want serial 1 and nothing written", c, err)
	}
	c, err := m.compose(nil)
	if err != nil || c.Index.Name != "project" || !slices.Equal(c.Paths, []string{m.doc}) {
		t.Fatalf("index compose = %+v, %v", c, err)
	}
	if _, err := m.compose(nil); !errors.Is(err, operations.ErrRefused) {
		t.Errorf("a compose over a document that it does not follow: %v, want ErrRefused", err)
	}
	follow := func(r *operations.ComposeIndexRequest) { r.Previous, r.Key = m.doc, m.key }
	if _, err := m.compose(follow); !errors.Is(err, operations.ErrRefused) {
		t.Errorf("a document before it that nobody signed: %v, want ErrRefused", err)
	}
	m.sign(m.doc, m.key)
	if c, err := m.compose(func(r *operations.ComposeIndexRequest) { follow(r); r.Previous = m.s.Serve("project", m.doc) }); err != nil || c.Index.Serial != 2 {
		t.Errorf("a compose after the document that is served = %+v, %v; want serial 2", c, err)
	}
	m.sign(m.doc, m.key)
	m.write("plugins/acme/other.yaml", u.entry("acme/connector-x", "", u.version("0.1.0", spec, "")))
	c, err = m.compose(follow)
	if !errors.Is(err, operations.ErrRefused) || len(c.Paths) != 0 ||
		!slices.ContainsFunc(c.Findings, func(f launch.Diagnostic) bool { return f.Check == "path" && f.File == "plugins/acme/other.yaml" }) {
		t.Errorf("an entry in the file of another id = %+v, %v; want ErrRefused with the finding path", c, err)
	}
	if i, err := u.ops.VerifyIndex(t.Context(), operations.VerifyIndexRequest{Caller: u.caller(), Document: m.doc, Key: m.key}); err != nil || i.Serial != 2 {
		t.Errorf("the document after a refused compose = %+v, %v; want serial 2 still, signed", i, err)
	}
	for why, change := range map[string]func(*operations.ComposeIndexRequest){
		"a relative repository":         func(r *operations.ComposeIndexRequest) { r.Dir = "index" },
		"a relative document":           func(r *operations.ComposeIndexRequest) { r.Out = "index.json" },
		"a previous one with no key":    func(r *operations.ComposeIndexRequest) { r.Previous = m.doc },
		"a key with no previous one":    func(r *operations.ComposeIndexRequest) { r.Key = m.key },
		"a previous one that is no URL": func(r *operations.ComposeIndexRequest) { r.Previous, r.Key = "index.json", m.key },
	} {
		if _, err := m.compose(change); !errors.Is(err, operations.ErrUsage) {
			t.Errorf("%s: %v, want ErrUsage", why, err)
		}
	}
}

func indexVerifies(t *testing.T, mount Mount) {
	u := use(t, mount, Setup{})
	if _, err := u.search("", ""); !errors.Is(err, operations.ErrUsage) {
		t.Errorf("a search with no index: %v, want ErrUsage", err)
	}
	m := u.market("project")
	first := m.doc
	m.entries(u.entry("acme/connector-x", "", u.version("0.1.0", u.pushed(), "")), u.entry("beta/hours", "acme/connector-x"))
	m.add(m.publish(false), "acme/*")
	for query, n := range map[string]int{"": 1, "CONNECTOR": 1, "acme connector for": 1, "x": 1, "hours": 0} {
		fs, err := u.search("", query)
		if err != nil || len(fs) != n || n == 1 && (fs[0].Index != "project" || fs[0].ID != "acme/connector-x" || fs[0].Version != "0.1.0" || !slices.Equal(fs[0].Systems, []string{"x"})) {
			t.Errorf("search %q = %+v, %v; want %d, inside the patterns of the index", query, fs, err, n)
		}
	}
	// The one that follows, and then the first again.
	m.doc = filepath.Join(u.s.Dir, "second.json")
	if _, err := m.compose(func(r *operations.ComposeIndexRequest) { r.Previous, r.Key = first, m.key }); err != nil {
		t.Fatal(err)
	}
	u.sign(m.doc, u.key("stranger"))
	u.s.Serve("project", m.doc)
	if fs, err := u.search("project", ""); !errors.Is(err, operations.ErrRefused) || len(fs) != 0 {
		t.Errorf("a document that another key signed: %v, %v; want ErrRefused", fs, err)
	}
	u.sign(m.doc, m.key)
	if fs, err := u.search("project", ""); err != nil || len(fs) != 1 {
		t.Errorf("the next document: %v, %v", fs, err)
	}
	u.s.Serve("project", first)
	if fs, err := u.search("project", ""); !errors.Is(err, operations.ErrRefused) || len(fs) != 0 {
		t.Errorf("a document of a lower serial: %v, %v; want ErrRefused", fs, err)
	}
	if _, err := u.search("site", ""); !errors.Is(err, operations.ErrUsage) {
		t.Errorf("a search in an index that trust.yaml does not name: %v, want ErrUsage", err)
	}
}

func indexTwo(t *testing.T, mount Mount) {
	u := use(t, mount, Setup{})
	spec := u.pushed()
	private, public := u.market("private"), u.market("public")
	private.entries()
	private.write("plugins/acme/none.yaml", u.entry("acme/none", "", u.version("0.1.0", spec, "it was never published")))
	public.entries(u.entry("acme/connector-x", "", u.version("0.1.0", spec, "")))
	private.add(private.publish(false), "acme/*")
	public.add(public.publish(false), "acme/connector-x")
	resolve := func(index string) (operations.Found, error) {
		return u.ops.Resolve(t.Context(), operations.SpecRequest{Caller: u.caller(), Home: u.s.Home, Spec: "acme/connector-x@0.1.0", Index: index})
	}
	if f, err := resolve(""); !errors.Is(err, operations.ErrUsage) || !strings.Contains(err.Error(), "private and public") {
		t.Errorf("an id that two may list: %+v, %v; want ErrUsage naming both", f, err)
	}
	if f, err := resolve("private"); !errors.Is(err, operations.ErrRefused) || f.Spec != "" {
		t.Errorf("the index that does not list the id: %+v, %v; want ErrRefused", f, err)
	}
	if f, err := resolve("public"); err != nil || f.Spec != spec || f.Index != "public" {
		t.Errorf("the index that lists it: %+v, %v; want %s", f, err, spec)
	}
	for _, r := range []operations.SpecRequest{{Spec: "acme/connector-x@0.1.0", Index: "site"}, {Spec: spec, Index: "public"}, {Spec: "acme"}} {
		r.Caller, r.Home = u.caller(), u.s.Home
		if _, err := u.ops.Inspect(t.Context(), r); !errors.Is(err, operations.ErrUsage) {
			t.Errorf("the spec %s of the index %q: %v, want ErrUsage", r.Spec, r.Index, err)
		}
	}
}

func indexInstall(t *testing.T, mount Mount) {
	u := use(t, mount, Setup{})
	m := u.market("project")
	spec := u.pushed()
	m.entries(u.entry("acme/connector-x", "", u.version("0.1.0", spec, "")))
	m.add(m.publish(false), "acme/*")
	if err := u.install("acme/connector-x@0.1.0", "dev"); err != nil {
		t.Fatal(err)
	}
	_, digest, _ := strings.Cut(spec, "@")
	h := u.homeOf("dev")
	if len(h.Locked) != 1 || h.Locked[0].ID != "acme/connector-x" || h.Locked[0].Digest != digest {
		t.Errorf("locked %+v; want acme/connector-x at %s", h.Locked, digest)
	}
	if len(h.Records) != 1 || h.Records[0].Digest != digest || h.Records[0].Index != "project" {
		t.Errorf("records %+v; want one that names the index project", h.Records)
	}
	if in, err := u.ops.Inspect(t.Context(), operations.SpecRequest{Caller: u.caller(), Home: u.s.Home, Spec: "acme/connector-x@0.1.0"}); err != nil || in.Digest != digest {
		t.Errorf("inspect = %+v, %v; want the digest %s", in, err, digest)
	}
	if v, err := u.verify("acme/connector-x@0.1.0"); err != nil || v.Digest != digest {
		t.Errorf("verify = %+v, %v; want the digest %s", v, err, digest)
	}
	// By its reference the same artifact came through no index.
	if err := errors.Join(u.remove("dev", "acme/connector-x"), u.install(spec, "dev")); err != nil {
		t.Fatal(err)
	}
	if h := u.homeOf("dev"); len(h.Records) != 1 || h.Records[0].Index != "" {
		t.Errorf("records %+v after an install by reference; want no index", h.Records)
	}
}

func indexTakedown(t *testing.T, mount Mount) {
	u := use(t, mount, Setup{})
	m := u.market("project")
	spec := u.pushed()
	m.entries(u.entry("acme/connector-x", "", u.version("0.2.0", spec, "it drops alerts"), u.version("0.1.0", spec, "")),
		u.entry("acme/logs", "acme/connector-x"), u.entry("acme/away", "beta/y"), u.entry("beta/y", "", u.version("0.1.0", spec, "gone")))
	m.add(m.publish(false), "acme/*")
	resolve := func(spec string) (operations.Found, error) {
		return u.ops.Resolve(t.Context(), operations.SpecRequest{Caller: u.caller(), Home: u.s.Home, Spec: spec})
	}
	if f, err := resolve("acme/connector-x"); err != nil || f.Version != "0.1.0" || f.RenamedFrom != "" {
		t.Errorf("the newest version = %+v, %v; want 0.1.0", f, err)
	}
	if f, err := resolve("acme/logs@0.1.0"); err != nil || f.ID != "acme/connector-x" || f.RenamedFrom != "acme/logs" {
		t.Errorf("a renamed id = %+v, %v; want acme/connector-x, renamed from acme/logs", f, err)
	}
	for spec, want := range map[string]string{"acme/connector-x@0.2.0": "it drops alerts", "acme/connector-x@0.3.0": "lists no", "acme/away": "beta/y"} {
		if f, err := resolve(spec); !errors.Is(err, operations.ErrRefused) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s = %+v, %v; want ErrRefused with %q", spec, f, err, want)
		}
	}
	if fs, err := u.search("", ""); err != nil || len(fs) != 3 || fs[0].RenamedTo != "beta/y" || fs[1].Version != "0.1.0" {
		t.Errorf("search = %+v, %v; want acme/away, acme/connector-x@0.1.0 and acme/logs", fs, err)
	}
}

func indexVerify(t *testing.T, mount Mount) {
	u := use(t, mount, Setup{})
	m := u.market("project")
	m.entries(u.entry("acme/connector-x", "", u.version("0.1.0", u.pushed(), "")))
	url := m.publish(false)
	verify := func(where, name, key string) (operations.IndexInfo, error) {
		return u.ops.VerifyIndex(t.Context(), operations.VerifyIndexRequest{Caller: u.caller(), Document: where, Key: key, Name: name})
	}
	for _, where := range []string{m.doc, url} {
		if i, err := verify(where, "project", m.key); err != nil || i.Name != "project" || i.Serial != 1 || i.Plugins != 1 || i.Expires.IsZero() {
			t.Errorf("index verify %s = %+v, %v", where, i, err)
		}
	}
	for why, c := range map[string]struct {
		where, name, key string
		want             error
	}{
		"another key":                  {m.doc, "", u.key("other"), operations.ErrRefused},
		"another name":                 {m.doc, "site", m.key, operations.ErrRefused},
		"no document":                  {filepath.Join(u.s.Dir, "none.json"), "", m.key, operations.ErrRefused},
		"a relative path":              {"index.json", "", m.key, operations.ErrUsage},
		"a relative key":               {m.doc, "", "index.pub", operations.ErrUsage},
		"a url that no index is under": {"http://plugins.example.org/index.json", "", m.key, operations.ErrUsage},
	} {
		if _, err := verify(c.where, c.name, c.key); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", why, err, c.want)
		}
	}
	if _, err := u.ops.SignIndex(t.Context(), operations.SignIndexRequest{Caller: u.caller(), Document: "index.json", Key: private(m.key)}); !errors.Is(err, operations.ErrUsage) {
		t.Errorf("index sign of a relative path: %v, want ErrUsage", err)
	}
}
