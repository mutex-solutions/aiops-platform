// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
	"oras.land/oras-go/v2/content/oci"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/signing"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/trust"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

const reviewType = "https://example.com/attestation/review/v1"

func TestTrustReadsTheSitesAdditionsPolicy(t *testing.T) {
	file := filepath.Join(t.TempDir(), "trust.yaml")
	if got, err := trust.Read(file); err != nil || got.Additions != "two-people" || len(got.Confirmers) != 0 {
		t.Fatalf("missing trust file: %+v, %v", got, err)
	}
	for _, mode := range []string{"two-people", "one-person", "off"} {
		got, err := trust.Parse(file, []byte("additions: "+mode+"\nconfirmers: ['https://login.example.org#ann#id', 'https://login.example.org#bob']\n"))
		if err != nil || got.Additions != mode || !slices.Equal(got.Confirmers, []string{"https://login.example.org#ann#id", "https://login.example.org#bob"}) {
			t.Errorf("additions %q: %+v, %v", mode, got, err)
		}
	}
}

func TestTrustAddKeepsTheInstallersConfirmers(t *testing.T) {
	home, prefix := Home{Dir: filepath.Join(t.TempDir(), "home")}, generate(t, t.TempDir(), "author")
	const begin, end = "# BEGIN prepare.sh confirmers", "# END prepare.sh confirmers"
	const issuer = "https://login.example.org"
	put(t, home, "trust.yaml", "additions: one-person # set by the operator\n"+begin+"\nconfirmers: [\""+issuer+"#ann\"]\n"+end+"\n")
	l := Library{LockWait: time.Second}
	if _, err := l.AddTrust(t.Context(), def.TrustRequest{Home: home.Dir, KeyFile: prefix + ".pub", IDs: []string{"acme/*"}}); err != nil {
		t.Fatal(err)
	}
	file := home.path("trust.yaml")
	b, err := os.ReadFile(file)
	if err != nil || !bytes.Contains(b, []byte(begin)) || !bytes.Contains(b, []byte(end)) || !bytes.Contains(b, []byte("# set by the operator")) {
		t.Fatalf("trust add did not keep the comments: %q, %v", b, err)
	}
	before, err := trust.Read(file)
	if err != nil || before.Additions != "one-person" || !slices.Equal(before.Confirmers, []string{issuer + "#ann"}) || len(before.Signers) != 1 {
		t.Fatalf("after trust add: %+v, %v", before, err)
	}
	t.Run("the installer can replace its confirmers after trust add", func(t *testing.T) {
		if _, err := exec.LookPath("openssl"); err != nil {
			t.Skip("prepare.sh requires openssl")
		}
		dir := t.TempDir()
		put(t, Home{Dir: dir}, "bootstrap.sql", "SELECT 1;\n")
		if err := os.WriteFile(filepath.Join(dir, "id"), []byte("#!/bin/sh\necho 1000\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), "sh", "../../../../deploy/compose/self-host-full/prepare.sh", "--home", home.Dir,
			"--state", filepath.Join(dir, "state"), "--platform-health", "none", "--bootstrap", filepath.Join(dir, "bootstrap.sql"),
			"--image", "registry.example/aiops@sha256:"+strings.Repeat("ab", 32), "--issuer", issuer, "--admin", "ann", "--approver", "bob")
		cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("prepare.sh: %v\n%s", err, out)
		}
		after, err := trust.Read(file)
		if err != nil || after.Additions != before.Additions || !slices.Equal(after.Confirmers, []string{issuer + "#bob"}) ||
			len(after.Signers) != 1 || after.Signers[0].KeyID != before.Signers[0].KeyID || !slices.Equal(after.Signers[0].IDs, before.Signers[0].IDs) {
			t.Errorf("after prepare: %+v, %v", after, err)
		}
	})
}

func TestTrustWritersRefuseAnExplicitFile(t *testing.T) {
	home, external := Home{Dir: t.TempDir()}, Home{Dir: t.TempDir()}
	put(t, home, "trust.yaml", "additions: one-person\n")
	put(t, external, "policy.yaml", "additions: off\n")
	file, key := external.path("policy.yaml"), generate(t, t.TempDir(), "author")+".pub"
	caller := def.Caller{Trust: file}
	l := Library{LockWait: time.Second}
	for name, write := range map[string]func() (def.Change, error){
		"trust add": func() (def.Change, error) {
			return l.AddTrust(t.Context(), def.TrustRequest{Caller: caller, Home: home.Dir, KeyFile: key, IDs: []string{"acme/*"}})
		},
		"index add": func() (def.Change, error) {
			return l.AddIndex(t.Context(), def.IndexRequest{Caller: caller, Home: home.Dir, KeyFile: key, IDs: []string{"acme/*"}, Name: "acme", URL: "https://example.org/index.json"})
		},
	} {
		if ch, err := write(); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), file) || len(ch.Written) != 0 {
			t.Errorf("%s: %+v, %v; want explicit trust refusal with nothing written", name, ch, err)
		}
	}
	if files := tree(t, home); !equal(files, map[string]string{"trust.yaml": "additions: one-person\n"}) {
		t.Errorf("the home files changed: %v", files)
	}
	if files := tree(t, external); !equal(files, map[string]string{"policy.yaml": "additions: off\n"}) {
		t.Errorf("the explicit trust files changed: %v", files)
	}
	if _, err := os.Stat(home.path(lockFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a writer took the lock: %v", err)
	}
}

// siteTrust is a trust.yaml with an index of a publisher whose key is pub, one of the
// project, and a signer that requires a review of its artifacts.
func siteTrust(pub string) string {
	key := "|\n      " + strings.ReplaceAll(strings.TrimSpace(pub), "\n", "\n      ")
	return "# the site's trust\nindexes:\n  # reviewed each quarter\n  - name: acme-plugins\n    url: https://plugins.example.com/index.json\n    key: " + key +
		"\n    ids: [acme/*]\n    requireAttestations: [\"" + reviewType + "\"]\n  - {name: project, url: \"https://example.com/index.json\", key: release, ids: [\"contrib/*\"]}\n" +
		"signers:\n  - key: " + key + "\n    ids: [acme/*]\n    requireAttestations: [\"" + reviewType + "\"]\n"
}

// trust add appends its entry and leaves indexes and requireAttestations as the operator
// wrote them, the comments among them; the library's reader then reads them with the key
// of each index, that of the release root by its word (ADR-067 decision 17).
func TestAppendTrustKeepsIndexes(t *testing.T) {
	l := Library{LockWait: time.Second}
	home, prefix := t.TempDir(), generate(t, t.TempDir(), "acme")
	pub, _ := os.ReadFile(prefix + ".pub")
	file := filepath.Join(home, "trust.yaml")
	before := siteTrust(string(pub))
	if err := os.WriteFile(file, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, r := range []def.TrustRequest{{IDs: []string{"beta/*"}}, {Distribution: true}} {
		r.Caller, r.Home, r.KeyFile = caller(), home, generate(t, t.TempDir(), "other")+".pub"
		if _, err := l.AddTrust(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
	after, _ := os.ReadFile(file)
	part := func(b []byte, field string) any {
		var m map[string]any
		if err := yaml.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		return m[field]
	}
	show := func(v any) string { b, _ := yaml.Marshal(v); return string(b) }
	if a, b := show(part([]byte(before), "indexes")), show(part(after, "indexes")); a != b || !bytes.Contains(after, []byte("# reviewed each quarter")) {
		t.Errorf("indexes before:\n%s\nafter:\n%s", a, after)
	}
	_, id, _ := signing.LoadPublicKey(pub)
	tr, err := trust.Read(file)
	if err != nil || len(tr.Signers) != 2 || len(tr.Indexes) != 2 {
		t.Fatalf("%+v, %v", tr, err)
	}
	x, p := tr.Index("acme-plugins"), tr.Index("project")
	if x.Key.ID != id || x.Key.Pub == nil || x.URL != "https://plugins.example.com/index.json" || !slices.Equal(x.IDs, []string{"acme/*"}) || !slices.Equal(x.Types, []string{reviewType}) {
		t.Errorf("the index of a publisher: %+v", x)
	}
	if p.Key.ID != def.Release || p.Key.Pub != nil {
		t.Errorf("the index of the project: %+v", p)
	}
	bad := strings.Replace(before, "key: release", "key: rel", 1)
	if err := os.WriteFile(file, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := trust.Read(file); err == nil || !strings.Contains(err.Error(), "the index project") {
		t.Errorf("an index whose key does not read: %v", err)
	}
}

// Install and verify refuse with check 5 an artifact of a signer whose entry requires an
// attestation that the key verifies on no referrer; with it, install hands the type to
// the gate and records it for boot. An attestation that another key signed is none.
func TestInstallRecordsTheVerifiedAttestations(t *testing.T) {
	t.Parallel()
	box := &packBox{sum: packSummary()}
	l := Library{Box: installBox{box}, LockWait: time.Second}
	out := filepath.Join(t.TempDir(), "artifact")
	if _, err := l.Pack(t.Context(), def.PackRequest{Caller: caller(), Dir: pluginDir(t, pack), Out: out}); err != nil {
		t.Fatal(err)
	}
	prefix, other := generate(t, t.TempDir(), "author"), generate(t, t.TempDir(), "other")
	if _, err := l.Sign(t.Context(), def.SignRequest{Caller: caller(), Out: out, Key: prefix + ".key"}); err != nil {
		t.Fatal(err)
	}
	pub, _ := os.ReadFile(prefix + ".pub")
	home := pluginDir(t, map[string]string{"trust.yaml": siteTrust(string(pub))})
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}
	install := func() (def.Change, error) {
		return l.Install(t.Context(), def.InstallRequest{Caller: caller(), Home: home, Profile: "dev", Spec: out})
	}
	reviewed := func(key, typ string) {
		t.Helper()
		desc, _, _ := layout(t, out)
		priv, _ := os.ReadFile(key + ".key")
		k, err := signing.LoadPrivateKey(priv, []byte("pw"))
		if err != nil {
			t.Fatal(err)
		}
		b, err := signing.SignStatement(k, []byte(`{"_type":"https://in-toto.io/Statement/v1","subject":[{"name":"acme/connector-x@0.1.0","digest":{"sha256":"`+
			desc.Digest.Encoded()+`"}}],"predicateType":"`+typ+`","predicate":{}}`))
		if err != nil {
			t.Fatal(err)
		}
		s, err := oci.NewWithContext(t.Context(), out)
		if err == nil {
			_, err = pushBundle(t.Context(), s, &desc, reviewType, b)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	const draft = "https://example.com/attestation/draft/v1"
	review := func(key string) { reviewed(key, reviewType) }
	// The last referrer says on its annotation that it is a review; the statement in it, which
	// the signer made, is another one.
	for _, step := range []func(){func() {}, func() { review(other) }, func() { reviewed(prefix, draft) }} {
		step()
		_, verr := l.Verify(t.Context(), def.SpecRequest{Caller: caller(), Spec: out, Home: home})
		_, ierr := install()
		for _, err := range []error{verr, ierr} {
			if !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "check 5: ") || !strings.Contains(err.Error(), "no verified attestation "+reviewType) {
				t.Errorf("without the review: %v; want check 5 naming it", err)
			}
		}
	}
	review(prefix)
	if _, err := install(); err != nil {
		t.Fatalf("with the review: %v", err)
	}
	g := box.gates[len(box.gates)-1]
	if g.Entry != "plugin install" || !slices.Equal(g.Attestations, []string{draft, reviewType}) {
		t.Errorf("the gate at install was given %+v", g)
	}
	files, _ := filepath.Glob(filepath.Join(home, "verified", "sha256-*", "record.yaml"))
	if len(files) != 1 {
		t.Fatalf("records %q", files)
	}
	if rec, _ := os.ReadFile(files[0]); !strings.Contains(string(rec), "\nattestations: ["+draft+", "+reviewType+"]\n") {
		t.Errorf("record.yaml:\n%s", rec)
	}
}

// plugin start holds a unit to what check 5 reads of indexes and of the required
// attestations at boot, so it starts none that the next boot denies (ADR-020 decision 46;
// ADR-067 decision 19).
func TestStartRefusesWhatTheIndexOfTheRecordNoLongerAllows(t *testing.T) {
	b := newUnitBox()
	l, home := site(t, b)
	digest := strings.TrimPrefix(lockDigest(t, home), "sha256:")
	rec, trust := filepath.Join(home, "verified", "sha256-"+digest, "record.yaml"), filepath.Join(home, "trust.yaml")
	record, _ := os.ReadFile(rec)
	signers, _ := os.ReadFile(trust)
	index := func(ids, more string) string {
		return string(signers) + "indexes:\n  - {name: project, url: \"https://example.com/index.json\", key: release, ids: [\"" + ids + "\"]" + more + "}\n"
	}
	for _, c := range []struct {
		name, record, trust, want string
	}{
		{"a listed index", "index: project\n", index("acme/*", ""), ""},
		{"an index that is not named", "index: project\n", string(signers), "came through the index project, which indexes of trust.yaml does not name"},
		{"an id outside its patterns", "index: project\n", index("beta/*", ""), "which trust.yaml lets list [beta/*] and not acme/echo-remote"},
		{"an attestation that the index requires", "index: project\n", index("acme/*", ", requireAttestations: [\""+reviewType+"\"]"), reviewType + ", which the index project requires"},
		{"an attestation that the signer requires", "", strings.Replace(string(signers), "    ids: ", "    requireAttestations: [\""+reviewType+"\"]\n    ids: ", 1), reviewType + ", which signer "},
	} {
		if err := errors.Join(os.WriteFile(rec, append(slices.Clone(record), c.record...), 0o600), os.WriteFile(trust, []byte(c.trust), 0o600)); err != nil {
			t.Fatal(err)
		}
		_, why := l.check5(t.Context(), Home{Dir: home}, "acme/echo-remote")
		if c.want == "" && why != "" || !strings.Contains(why, c.want) {
			t.Errorf("%s: %q, want %q", c.name, why, c.want)
		}
	}
	if err := os.WriteFile(trust, []byte("signers: 3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, why := l.check5(t.Context(), Home{Dir: home}, "acme/echo-remote"); why == "" {
		t.Error("a trust.yaml that does not read denies nothing")
	}
}

// What boot refuses of trust.yaml denies here too: one entry of another signer or index is
// enough, as boot then trusts nothing of the file.
func TestStartRefusesTheTrustThatBootRefuses(t *testing.T) {
	b := newUnitBox()
	l, home := site(t, b)
	file := filepath.Join(home, "trust.yaml")
	signers, _ := os.ReadFile(file)
	pub, _ := os.ReadFile(generate(t, t.TempDir(), "other") + ".pub")
	key := "|\n      " + strings.ReplaceAll(strings.TrimSpace(string(pub)), "\n", "\n      ")
	index := func(name, url, key, ids, more string) string {
		return "indexes:\n  - name: " + name + "\n    url: " + url + "\n    ids: [" + ids + "]\n    key: " + key + "\n" + more
	}
	const at = "https://example.com/index.json"
	for name, c := range map[string]struct {
		more string
		ok   bool
	}{
		"an index of a publisher":              {index("acme", at, key, "acme/*", "    requireAttestations: [\""+reviewType+"\"]\n"), true},
		"an index on the loopback":             {index("acme", "http://127.0.0.1:8080/index.json", key, "acme/*", ""), true},
		"the release index":                    {index("project", at, "release", "\"aiops/*\", \"contrib/*\"", ""), true},
		"a reserved owner in another index":    {index("acme", at, key, "aiops/*", ""), false},
		"an index over plain http":             {index("acme", "http://192.0.2.1/index.json", key, "acme/*", ""), false},
		"an index url with a query":            {index("acme", at+"?a=b", key, "acme/*", ""), false},
		"a misspelt field":                     {index("acme", at, key, "acme/*", "    requireAttestation: [\""+reviewType+"\"]\n"), false},
		"a field of a later release":           {"revoked: []\n", false},
		"a predicate type that is no URI":      {index("acme", at, key, "acme/*", "    requireAttestations: [review]\n"), false},
		"an index with no ids":                 {index("acme", at, key, "", ""), false},
		"an index name that is no name":        {index("Acme", at, key, "acme/*", ""), false},
		"one index twice":                      {index("acme", at, key, "acme/*", "") + "  - {name: acme, url: \"" + at + "\", key: release, ids: [\"acme/*\"]}\n", false},
		"a signer of a reserved owner":         {"  - key: " + key + "\n    ids: [aiops/*]\n", false},
		"a signer of what is no id":            {"  - key: " + key + "\n    ids: [acme]\n", false},
		"a signer for what is no runtime":      {"  - key: " + key + "\n    ids: [beta/*]\n    runtimes: [wasm]\n", false},
		"a second document, which nobody read": {"---\nsigners: []\n", false},
	} {
		if err := os.WriteFile(file, []byte(strings.TrimSuffix(string(signers), "\n")+"\n"+c.more), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, why := l.check5(t.Context(), Home{Dir: home}, "acme/echo-remote"); (why == "") != c.ok {
			t.Errorf("%s: %q; want a refusal: %v", name, why, !c.ok)
		}
	}
}

// The two readers of trust.yaml give one verdict on each file of the table that boot keeps, so
// plugin start starts no unit that the next boot denies (ADR-067 decision 19).
func TestTheVerdictsOnTrustAreThoseOfBoot(t *testing.T) {
	data, err := os.ReadFile("../../../../boot/testdata/trust-verdicts.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, File string
		Reads      bool
	}
	if err := yaml.Unmarshal(data, &cases); err != nil || len(cases) == 0 {
		t.Fatal(err)
	}
	pub, err := os.ReadFile(generate(t, t.TempDir(), "signer") + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "trust.yaml")
	for _, c := range cases {
		if err := os.WriteFile(file, []byte(strings.ReplaceAll(c.File, "KEY", strconv.Quote(string(pub)))), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := trust.Read(file); (err == nil) != c.Reads {
			t.Errorf("%s: %v; want it to read: %v", c.Name, err, c.Reads)
		}
	}
}
