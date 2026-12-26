// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content/oci"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/index"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/signing"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
)

// compose checks a repository that lists es, after the document before where prev is not nil.
func (m *market) compose(prev *index.Document, es ...index.Plugin) (def.ComposedIndex, string, error) {
	m.t.Helper()
	repo, said := m.t.TempDir(), &strings.Builder{}
	files := map[string]string{"index.yaml": "{name: project, lifetime: 24h, project: true}\n"}
	for _, e := range es {
		e.Versions = slices.Clone(e.Versions)
		files["plugins/"+e.ID+".yaml"] = yamlEntry(m.t, e)
	}
	writeTree(m.t, repo, files)
	r := def.ComposeIndexRequest{Caller: caller(), Dir: repo, Check: true, Against: []def.IndexRelease{{Version: "0.1.0", Manifest: filepath.Join(repo, "index.yaml")}}}
	r.Progress = said
	if prev != nil {
		key := generate(m.t, m.t.TempDir(), "index")
		m.publish("project", key, bytesOf(m.t, prev))
		r.Previous, r.Key = m.url+"/project.json", key+".pub"
	}
	ctx, cancel := context.WithTimeout(m.t.Context(), time.Minute)
	defer cancel()
	c, err := m.l.ComposeIndex(ctx, r)
	return c, said.String(), err
}

// finds reports whether a finding of check has text, as a warning or not.
func finds(fs []launch.Diagnostic, check, text string, warning bool) bool {
	return slices.ContainsFunc(fs, func(f launch.Diagnostic) bool {
		return f.Check == check && f.Warning == warning && strings.Contains(f.Text, text)
	})
}

// by signs in the layout out what sign returns for the name and the digest of its artifact, with the
// private key at prefix, and pushes it to reg.
func (m *market) by(reg *ocitest.Registry, out, prefix string, sign func(name string, d ocispec.Descriptor) map[string][]byte) string {
	m.t.Helper()
	pem, err := os.ReadFile(prefix + ".key")
	if err != nil {
		m.t.Fatal(err)
	}
	k, err := signing.LoadPrivateKey(pem, []byte("pw"))
	if err != nil {
		m.t.Fatal(err)
	}
	s, err := oci.NewWithContext(m.t.Context(), out)
	if err != nil {
		m.t.Fatal(err)
	}
	d, err := layoutArtifact(m.t.Context(), s, out)
	if err != nil {
		m.t.Fatal(err)
	}
	for pt, st := range sign("acme/connector-x@0.1.0", d) {
		b, err := signing.SignStatement(k, st)
		if err == nil {
			_, err = pushBundle(m.t.Context(), s, &d, pt, b)
		}
		if err != nil {
			m.t.Fatal(err)
		}
	}
	p, err := m.l.Push(m.t.Context(), def.PushRequest{Caller: caller(), Out: out, Registry: reg.Host + "/x"})
	if err != nil {
		m.t.Fatal(err)
	}
	return p.Spec
}

// An artifact is held to the key that the entry of its publisher names, and its attestation to its
// own digest: one of another digest is refused, though the key signed both (07 section 9, "the
// attestation subject"). The level that an entry shows is that of the statement.
func TestAnEntryIsHeldToTheSignatures(t *testing.T) {
	t.Parallel()
	m, reg := newMarket(t), ocitest.New(t, ocitest.Options{})
	good := m.packed(reg, "0.1.0", pack)
	if c, said, err := m.compose(nil, good); err != nil || len(c.Findings) != 0 || !strings.Contains(said, "not evaluated") {
		t.Fatalf("a good entry: %+v, %v, saying %q", c, err, said)
	}
	level := good
	level.Versions = slices.Clone(good.Versions)
	level.Versions[0].Attestations = []index.Attestation{{Type: attestationURI, Digest: good.Versions[0].Attestations[0].Digest, Level: "live"}}
	if c, _, err := m.compose(nil, level); !errors.Is(err, def.ErrRefused) || !finds(c.Findings, "attestation", "live", false) {
		t.Errorf("a level that no statement has: %+v, %v", c, err)
	}

	prefix, out := generate(t, t.TempDir(), "author"), filepath.Join(t.TempDir(), "artifact")
	if _, err := m.l.Pack(t.Context(), def.PackRequest{Caller: caller(), Dir: pluginDir(t, m.own("0.1.0", pack)), Out: out}); err != nil {
		t.Fatal(err)
	}
	foreign := m.entry("0.1.0", m.own("0.1.0", pack), prefix, "sha256:"+strings.Repeat("ab", 32))
	foreign.Versions[0].Artifact = m.by(reg, out, prefix, func(name string, d ocispec.Descriptor) map[string][]byte {
		return map[string][]byte{signURI: signatureOf(name, d.Digest.Encoded()), attestationURI: def.Statement("acme/connector-x", "0.1.0", strings.Repeat("ab", 32), nil, nil, nil)}
	})
	if c, _, err := m.compose(nil, foreign); !errors.Is(err, def.ErrRefused) || !finds(c.Findings, "attestation", "", false) || finds(c.Findings, "signature", "", false) {
		t.Errorf("an attestation of another digest: %+v, %v", c, err)
	}
}

// The review of a person is asked for by a line that refuses nothing: the tools that a row of
// aiops/tool-mcp offers, and a publisher whose keys changed (07 section 9; ADR-067 decision 16).
func TestAReviewerIsAsked(t *testing.T) {
	t.Parallel()
	m, reg := newMarket(t), ocitest.New(t, ocitest.Options{})
	files := map[string]string{"bundle.yaml": "- insert: [{id: logs, plugin: aiops/tool-mcp, roles: [api], enabled: false, config: {allow: [query, hits]}}]\n"}
	for k, v := range pack {
		if files[k] == "" {
			files[k] = v
		}
	}
	if c, _, err := m.compose(nil, m.packed(reg, "0.1.0", files)); err != nil || !finds(c.Findings, "review", `the row logs of aiops/tool-mcp offers ["query" "hits"]`, true) {
		t.Errorf("a row of aiops/tool-mcp: %+v, %v", c, err)
	}
	one, two := m.packed(reg, "0.1.0", pack), m.packed(reg, "0.2.0", pack)
	prev := document("project", 1, one)
	two.Versions = append(two.Versions, one.Versions...)
	other, err := os.ReadFile(generate(t, t.TempDir(), "other") + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	two.Publisher.Keys = append(two.Publisher.Keys, string(other))
	if c, _, err := m.compose(prev, two); err != nil || !finds(c.Findings, "review", "keys", true) {
		t.Errorf("a new version with one more key: %+v, %v", c, err)
	}
}

// A release of an index is not stopped by a registry that is gone: a version that the document
// before lists as it is keeps what is known of it. A new version has to be there.
func TestAnArtifactThatIsGoneStopsNoIndex(t *testing.T) {
	t.Parallel()
	m, reg := newMarket(t), ocitest.New(t, ocitest.Options{})
	e := m.packed(reg, "0.1.0", pack)
	e.Versions[0].Artifact = "oci://" + reg.Host + "/gone@sha256:" + strings.Repeat("cd", 32)
	if c, _, err := m.compose(document("project", 1, e), e); err != nil || !finds(c.Findings, "artifact", "gone", true) {
		t.Errorf("a listed version: %+v, %v; want a warning", c, err)
	}
	if c, _, err := m.compose(nil, e); !errors.Is(err, def.ErrRefused) || !finds(c.Findings, "artifact", "gone", false) {
		t.Errorf("a new version: %+v, %v; want a refusal", c, err)
	}
}

// drips returns the address of a registry that is reg, but answers a request for the referrers of an
// artifact with one byte after the other for ever, and a channel that has each such request.
func drips(t testing.TB, reg *ocitest.Registry) (string, <-chan string) {
	t.Helper()
	asked := make(chan string, 100)
	to := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: reg.Host})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if !strings.Contains(q.URL.Path, "/referrers/") {
			to.ServeHTTP(w, q)
			return
		}
		asked <- q.URL.Path
		w.Header().Set("Content-Type", ocitest.IndexType)
		for q.Context().Err() == nil {
			_, _ = w.Write([]byte(" "))
			w.(http.Flusher).Flush()
			time.Sleep(20 * time.Millisecond)
		}
	}))
	t.Cleanup(func() { s.CloseClientConnections(); s.Close() })
	return strings.TrimPrefix(s.URL, "http://"), asked
}

// A registry that answers without end stops no index either: what is listed is a warning after the
// bound of one artifact, and what else is on that registry is not waited for again.
func TestARegistryThatDripsStopsNoIndex(t *testing.T) {
	t.Parallel()
	m, reg := newMarket(t), ocitest.New(t, ocitest.Options{})
	m.l.pull = 500 * time.Millisecond
	host, asked := drips(t, reg)
	e := m.packed(reg, "0.1.0", pack)
	e.Versions[0].Artifact = strings.Replace(e.Versions[0].Artifact, reg.Host, host, 1)
	other := e
	other.ID, other.Versions = "acme/notifier-x", slices.Clone(e.Versions)
	other.Versions[0].Artifact = strings.Replace(other.Versions[0].Artifact, "/x@", "/y@", 1)
	c, _, err := m.compose(document("project", 1, e, other), e, other)
	if err != nil || len(c.Findings) != 2 || !finds(c.Findings, "artifact", "within 500ms", true) || !finds(c.Findings, "artifact", host+" did not answer in time before", true) {
		t.Errorf("two listed versions: %+v, %v; want two warnings", c, err)
	}
	if len(asked) != 1 {
		t.Errorf("the registry was asked %d times", len(asked))
	}
	if c, _, err := m.compose(nil, e); !errors.Is(err, def.ErrRefused) || !finds(c.Findings, "artifact", "within 500ms", false) {
		t.Errorf("a new version: %+v, %v; want a refusal", c, err)
	}
}

// A new version is refused where no release that is named admits it, and is listed with its compat
// where one does. What was listed before is never refused by a release that came after.
func TestTheGateOfANewVersion(t *testing.T) {
	t.Parallel()
	m, reg := newMarket(t), ocitest.New(t, ocitest.Options{})
	e := m.packed(reg, "0.1.0", pack)
	m.box.deny = []launch.Clause{{Check: 2, Clause: "definition", Outcome: launch.OutcomeDeny, Reason: "echoers 0.2 is not served"}}
	if c, _, err := m.compose(nil, e); !errors.Is(err, def.ErrRefused) || !finds(c.Findings, "gate", "check 2 definition: echoers 0.2 is not served", false) {
		t.Errorf("a new version: %+v, %v; want a refusal", c, err)
	}
	if c, _, err := m.compose(document("project", 1, e), e); err != nil || !finds(c.Findings, "gate", "check 2 definition: echoers 0.2 is not served", true) {
		t.Errorf("a listed version: %+v, %v; want a warning", c, err)
	}
}

// Text that an MCP server wrote is found where a pack records it: a list of tools as JSON, as
// lines of it, in YAML, and in the body of a recorded answer.
func TestRecordedToolTextIsFound(t *testing.T) {
	t.Parallel()
	m, reg := newMarket(t), ocitest.New(t, ocitest.Options{})
	list := `{"tools":[{"name":"query","inputSchema":{"type":"object"}}]}`
	for name, text := range map[string]string{
		"fixtures/x/tools.json":  list,
		"fixtures/x/tools.jsonl": "{}\n" + `{"result":` + list + "}\n",
		"fixtures/x/tools.yaml":  "tools:\n  - name: query\n    inputSchema: {type: object}\n",
		"content/tools.txt":      "event: message\ndata: " + list + "\n\n",
		"fixtures/x/tape.json":   `{"response":{"body":"{\"tools\":[{\"name\":\"query\",\"inputSchema\":{}}]}"}}`,
	} {
		files := map[string]string{name: text}
		for k, v := range pack {
			files[k] = v
		}
		if c, _, err := m.compose(nil, m.packed(reg, "0.1.0", files)); !errors.Is(err, def.ErrRefused) || !finds(c.Findings, "tool-text", name[strings.LastIndex(name, "/")+1:], false) {
			t.Errorf("%s: %+v, %v; want a refusal by tool-text", name, c, err)
		}
	}
	files := map[string]string{"fixtures/x/rows.json": `{"tools":[{"name":"query"}],"inputSchema":"none"}`, "fixtures/x/half.json": `{"tools":`}
	for k, v := range pack {
		files[k] = v
	}
	if c, _, err := m.compose(nil, m.packed(reg, "0.1.0", files)); err != nil || len(c.Findings) != 0 {
		t.Errorf("no tool text: %+v, %v", c, err)
	}
}

// Under an open licence the recorded text travels with the text of that licence (07-c4-plugin-sdk.md section 8.4).
func TestRecordedToolTextHasItsLicence(t *testing.T) {
	m, reg := newMarket(t), ocitest.New(t, ocitest.Options{})
	list := `{"attribution":"The tool list of x 1","tools":[{"name":"query","inputSchema":{"type":"object"}}]}`
	for what, c := range map[string]struct {
		licence string
		refused bool
	}{"none": {"", true}, "an empty one": {" \n", true}, "its text": {"Apache License", false}} {
		files := map[string]string{"fixtures/x-1/tool-list.json": list}
		if c.licence != "" {
			files["fixtures/x-1/LICENSE"] = c.licence
		}
		for k, v := range pack {
			files[k] = v
		}
		got, _, _ := m.compose(nil, m.packed(reg, "0.1.0", files))
		if refused := finds(got.Findings, "tool-text", "fixtures/x-1/LICENSE", false); refused != c.refused {
			t.Errorf("%s: %+v; want a refusal that names the file: %t", what, got, c.refused)
		}
	}
}

// The release key that the binary carries signs an artifact with no module under a reserved
// owner: a pack under contrib/, and remote code under either (ADR-067 decision 20; ADR-020
// decision 49). It signs no pack under aiops/ and nothing of another owner.
func TestTheReleaseKeySignsWhatIsReserved(t *testing.T) {
	t.Parallel()
	m := newMarket(t)
	prefix := generate(t, t.TempDir(), "release")
	pub, _ := os.ReadFile(prefix + ".pub")
	_, id, err := signing.LoadPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	release := m.l
	release.Box = indexBox{installBox{m.box}, pub}
	for owner, ok := range map[string]bool{"contrib": true, "aiops": false, "acme": false} {
		files := map[string]string{}
		for k, v := range pack {
			files[k] = strings.ReplaceAll(v, "acme", owner)
		}
		m.box.sum.ID = owner + "/connector-x"
		out := filepath.Join(t.TempDir(), "artifact")
		if _, err := m.l.Pack(t.Context(), def.PackRequest{Caller: caller(), Dir: pluginDir(t, files), Out: out}); err != nil {
			t.Fatal(err)
		}
		if _, err := m.l.Sign(t.Context(), def.SignRequest{Caller: caller(), Out: out, Key: prefix + ".key"}); err != nil {
			t.Fatal(err)
		}
		v, err := release.Verify(t.Context(), def.SpecRequest{Caller: caller(), Home: m.home, Spec: out})
		if ok && (err != nil || v.Signer != id) || !ok && (!errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "check 5")) {
			t.Errorf("verify of %s/connector-x: %+v, %v; want it admitted: %t", owner, v, err, ok)
		}
		if _, err := m.l.Verify(t.Context(), def.SpecRequest{Caller: caller(), Home: m.home, Spec: out}); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "check 5") {
			t.Errorf("a binary with no release key, on %s/connector-x: %v; want check 5", owner, err)
		}
		_, err = release.Install(t.Context(), def.InstallRequest{Caller: caller(), Home: m.home, Profile: "dev", Spec: out})
		if ok != (err == nil) {
			t.Errorf("install of %s/connector-x: %v; want it admitted: %t", owner, err, ok)
		}
	}
	h, err := m.l.Home(t.Context(), def.HomeRequest{Home: m.home, Profile: "dev"})
	if err != nil || len(h.Records) != 1 || h.Records[0].Signer != id {
		t.Errorf("the records %+v, %v; want one with the id of the release key", h.Records, err)
	}
}

// A caller that hands its dialer over reaches a registry and an index through it alone: no proxy
// of the environment, and nothing where it refuses (ADR-067 decision 4). It is not parallel: it gives
// the transport that every test of the process shares a proxy.
func TestTheLibraryDialsWithTheDialOfItsCaller(t *testing.T) {
	m, reg := newMarket(t), ocitest.New(t, ocitest.Options{})
	key := m.index("project", "acme/*")
	e := m.packed(reg, "0.1.0", pack)
	m.publish("project", key, bytesOf(t, document("project", 1, e)))
	var dials atomic.Int32
	refuse := false
	c := caller()
	c.Dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		if dials.Add(1); refuse {
			return nil, errors.New("refused by the dialer")
		}
		return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, network, address)
	}
	calls := map[string]func() error{
		"search": func() error {
			_, err := m.l.Search(t.Context(), def.SearchRequest{Caller: c, Home: m.home})
			return err
		},
		"inspect": func() error {
			_, err := m.l.Inspect(t.Context(), def.SpecRequest{Caller: c, Home: m.home, Spec: e.Versions[0].Artifact})
			return err
		},
	}
	for name, call := range calls {
		refuse = false
		before := dials.Load()
		if err := call(); err != nil || dials.Load() == before {
			t.Errorf("%s: %v, with %d dials", name, err, dials.Load()-before)
		}
		refuse = true
		if err := call(); err == nil || !strings.Contains(err.Error(), "refused by the dialer") {
			t.Errorf("%s where the dialer refuses: %v", name, err)
		}
	}
	// A proxy would resolve the name and dial it itself.
	shared := http.DefaultTransport.(*http.Transport)
	before := shared.Proxy
	shared.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: "127.0.0.1:1"})
	defer func() { shared.Proxy = before }()
	asked := ""
	c.Dial = func(_ context.Context, _, address string) (net.Conn, error) {
		asked = address
		return nil, errors.New("refused by the dialer")
	}
	if _, err := m.l.VerifyIndex(t.Context(), def.VerifyIndexRequest{Caller: c, Document: "https://index.invalid/index.json", Key: key + ".pub"}); err == nil || asked != "index.invalid:443" {
		t.Errorf("beside a proxy the dialer was asked for %q: %v", asked, err)
	}
}

// A contributor to harnesses holds no secret that a departure from its contract does not explain.
func TestASecretOfAHarnessIsFound(t *testing.T) {
	says := func(registers string) string {
		return strings.Join(misstated(index.Plugin{}, index.Release{}, false, []byte("registers: [{key: "+registers+", major: 0}]\ncapabilities: {secrets: [token]}\n")), "\n")
	}
	if got := says("harnesses"); !strings.Contains(got, "capabilities.secrets") {
		t.Errorf("a harness with a secret = %q, want the finding", got)
	}
	if got := says("tools"); strings.Contains(got, "capabilities.secrets") {
		t.Errorf("a tool with a secret = %q, want no finding of it", got)
	}
}
