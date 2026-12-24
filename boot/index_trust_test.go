// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// The S6a part of trust.yaml, of a record and of check 5 (ADR-020 decision 47; ADR-067
// decisions 17 to 19): indexes, the attestations that a signer or an index requires, and
// the index through which install resolved an artifact.

const reviewType = "https://example.com/attestation/review/v1"

// indexesText is an indexes field with one index of a publisher and the project's.
func indexesText() string {
	return "indexes:\n  - name: acme-plugins\n    url: https://plugins.example.com/index.json\n    key: |\n" + indent(keyP256, 6) +
		"\n    ids: [acme/*, beta/echoer]\n    requireAttestations: [\"" + reviewType + "\", \"" + AttestationType + "\"]\n" +
		"  - name: project\n    url: http://127.0.0.1:8099/index.json\n    key: release\n    ids: [acme/connector-x, aiops/*, contrib/*]\n"
}

func TestReadTrustIndexes(t *testing.T) {
	src := trustFile() + indexesText()
	src = strings.Replace(src, "    ids: [acme/connector-x]\n", "    ids: [acme/connector-x]\n    requireAttestations: [\""+reviewType+"\"]\n", 1)
	got, err := ReadTrust(fstest.MapFS{"trust.yaml": {Data: []byte(src)}})
	want := []TrustIndex{
		{Name: "acme-plugins", URL: "https://plugins.example.com/index.json", KeyID: keyP256ID, IDs: []string{"acme/*", "beta/echoer"},
			RequireAttestations: []string{reviewType, AttestationType}},
		{Name: "project", URL: "http://127.0.0.1:8099/index.json", KeyID: ReleaseRoot, IDs: []string{"acme/connector-x", "aiops/*", "contrib/*"}},
	}
	if err != nil || !reflect.DeepEqual(got.Indexes, want) || got.Signers[0].RequireAttestations != nil ||
		!slices.Equal(got.Signers[1].RequireAttestations, []string{reviewType}) {
		t.Fatalf("%v\n got %+v\nwant %+v", err, got, want)
	}
	const list = "ids: [acme/*, beta/echoer]\n    requireAttestations"
	for _, c := range []struct {
		name  string
		edits []string
		rule  Rule
		want  string
	}{
		{"an unknown field", []string{"    url: https", "    mirror: x\n    url: https"}, RuleUnknownField, `"mirror"`},
		{"requireAttestations beside indexes", []string{"indexes:\n", "requireAttestations: []\nindexes:\n"}, RuleUnknownField, `"requireAttestations"`},
		{"no name", []string{"  - name: acme-plugins\n    url", "  - url"}, RuleTrust, "an index states name"},
		{"a name that is no name", []string{"name: acme-plugins", "name: Acme"}, RuleTrust, `name "Acme"`},
		{"one name twice", []string{"name: acme-plugins", "name: project"}, RuleTrust, "indexes names project twice"},
		{"no key", []string{"    key: release\n    ids: [acme/connector-x, a", "    ids: [acme/connector-x, a"}, RuleTrust, "an index states key"},
		{"no ids", []string{"    " + list, "    requireAttestations"}, RuleTrust, "an index states ids"},
		{"empty ids", []string{list, "ids: []\n    requireAttestations"}, RuleTrust, "at least one id pattern"},
		{"ids not sorted", []string{list, "ids: [beta/echoer, acme/*]\n    requireAttestations"}, RuleTrust, "ids is a set"},
		{"any id", []string{list, "ids: [\"*\"]\n    requireAttestations"}, RuleTrust, `ids entry "*"`},
		{"aiops with another key than the release key", []string{list, "ids: [aiops/*]\n    requireAttestations"}, RuleTrust, `ids entry "aiops/*"`},
		{"contrib with another key than the release key", []string{list, "ids: [contrib/runbooks]\n    requireAttestations"}, RuleTrust, `ids entry "contrib/runbooks"`},
		{"http to another host", []string{"http://127.0.0.1", "http://192.0.2.1"}, RuleTrust, "url"},
		{"another scheme", []string{"https://plugins", "oci://plugins"}, RuleTrust, "url"},
		{"no host", []string{"https://plugins.example.com/", "https:///"}, RuleTrust, "url"},
		{"a password in the url", []string{"https://plugins", "https://a:b@plugins"}, RuleTrust, "url"},
		{"a query", []string{"/index.json\n    key: |", "/index.json?v=1\n    key: |"}, RuleTrust, "url"},
		{"what is no url", []string{"https://plugins.example.com/", "https://[/"}, RuleTrust, "url"},
		{"an attestation that is no URI", []string{"\"" + reviewType + "\", ", "\"Review\", "}, RuleTrust, `requireAttestations entry "Review"`},
	} {
		text := strings.NewReplacer(c.edits...).Replace(indexesText())
		if text == indexesText() {
			t.Fatalf("%s: the edit changed nothing", c.name)
		}
		_, err := ReadTrust(fstest.MapFS{"trust.yaml": {Data: []byte(text)}})
		var e *Error
		if !errors.As(err, &e) || e.Rule != c.rule || !strings.Contains(e.Msg, c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	for _, host := range []string{"localhost:8099", "[::1]:8099"} {
		text := strings.Replace(indexesText(), "127.0.0.1:8099", host, 1)
		if _, err := ReadTrust(fstest.MapFS{"trust.yaml": {Data: []byte(text)}}); err != nil {
			t.Errorf("http to %s: %v", host, err)
		}
	}
}

// The record of an artifact names the index that its spec came through and the
// attestations that verified beside the conformance attestation; that of a distribution
// names neither.
func TestReadRecordOfAnArtifactOfAnIndex(t *testing.T) {
	home := records()
	add := func(hex, text string) {
		f := home["verified/sha256-"+hex+"/record.yaml"]
		f.Data = append(slices.Clone(f.Data), text...)
	}
	add(hexA, "index: project\nattestations: ["+reviewType+"]\n")
	if got, err := ReadRecord(home, "sha256:"+hexA); err != nil || got.Index != "project" || !slices.Equal(got.Attestations, []string{reviewType}) {
		t.Errorf("%+v, %v", got, err)
	}
	for _, text := range []string{"index: Project\n", "attestations: [review]\n", "attestations: [" + reviewType + ", " + reviewType + "]\n"} {
		home = records()
		add(hexB, text)
		var e *Error
		if _, err := ReadRecord(home, "sha256:"+hexB); !errors.As(err, &e) || e.Rule != RuleRecord {
			t.Errorf("%q: %v", text, err)
		}
	}
	for _, text := range []string{"index: project\n", "attestations: []\n"} {
		home = records()
		add(hexC, text)
		if _, err := ReadRecord(home, "sha256:"+hexC); err == nil || !strings.Contains(err.Error(), "only when its kind is artifact") {
			t.Errorf("a distribution with %q: %v", text, err)
		}
	}
}

// Check 5 denies an artifact that came through an index which trust.yaml does not let
// list its id, or no longer names: every row of it is detached, and the dump names the
// clause (08-profiles-roadmap-adrs.md, section 1.6, check 5; ADR-067 decision 19). The
// artifact is signed by a signer that trust.yaml lists for it, so nothing else denies it.
func TestCheck5DeniesAnIdItsIndexMayNotList(t *testing.T) {
	const others = "indexes:\n  - {name: project, url: \"https://plugins.example.com/index.json\", key: release, ids: [%]}\n"
	for _, c := range []struct {
		name, id, index, indexes string
		want                     string // the one failure of check 5, "" for an admitted row
	}{
		{"a pattern that covers it", "acme/echo", "project", strings.Replace(others, "%", "\"acme/*\"", 1), ""},
		{"its id", "acme/echo", "project", strings.Replace(others, "%", "acme/echo", 1), ""},
		{"no index", "acme/echo", "", "", ""},
		{"an id outside its patterns", "other/x", "project", strings.Replace(others, "%", "\"acme/*\"", 1),
			"index: row \"x:e1\": the installed artifact other/x: it came through the index project, which trust.yaml lets list [acme/*] and not other/x"},
		{"an index that is not named", "acme/echo", "project", "", "index: row \"echo:e1\": the installed artifact acme/echo: it came through the index project, which indexes of trust.yaml does not name"},
	} {
		fx := newRemoteFix(remoteText("acme/echo"))
		_, name, _ := strings.Cut(c.id, "/")
		fx.reinstall(c.id)
		if c.index != "" {
			fx.record("kind: artifact\n", "kind: artifact\nindex: "+c.index+"\n")
		}
		fx.trustEdit = func(s string) string {
			return strings.Replace(s, "ids: [acme/*]", "ids: [acme/*, other/*]", 1) + c.indexes
		}
		a, _ := fx.admit(t)
		got := slotFails(a.Gate, CheckTrust, name+":e1")
		if c.want == "" && len(got) != 0 || c.want != "" && (len(got) != 1 || !strings.HasPrefix(got[0], c.want)) {
			t.Errorf("%s: check 5 gives %q, want %q", c.name, got, c.want)
		}
		line := `gate check 5 (Trust), rule index`
		if dump := RenderDump(a); strings.Contains(dump, line) != (c.want != "") {
			t.Errorf("%s: the dump names the clause: %v\n%s", c.name, c.want == "", dump)
		}
	}
}

// Check 5 denies an artifact whose record lacks an attestation that an entry of its
// signer, or the index that it came through, requires; every entry that covers it counts,
// so an entry never takes away what another asks. The conformance attestation is in the
// record beside the others, and an unsigned artifact has none that a key verified.
func TestCheck5DeniesAMissingRequiredAttestation(t *testing.T) {
	quoted := func(s string) string { return `"` + s + `"` }
	index := func(types string) string {
		return "indexes:\n  - {name: project, url: \"https://plugins.example.com/index.json\", key: release, ids: [acme/echo], requireAttestations: [" + types + "]}\n"
	}
	for _, c := range []struct {
		name    string
		signer  string // requireAttestations of the signer
		indexes string
		record  string   // what the record gains
		want    []string // a part of each failure of check 5
	}{
		{"the conformance attestation, by the signer", quoted(AttestationType), "", "", nil},
		{"the conformance attestation, by the index", "", index(quoted(AttestationType)), "index: project\n", nil},
		{"a review that is recorded", quoted(reviewType), index(quoted(reviewType)), "index: project\nattestations: [" + reviewType + "]\n", nil},
		{"an index that it did not come through", "", index(quoted(reviewType)), "", nil},
		{"a review, by the signer", quoted(reviewType), "", "", []string{reviewType + ", which signer " + keyP256ID + " requires"}},
		{"a review, by the index", "", index(quoted(reviewType)), "index: project\n", []string{reviewType + ", which the index project requires"}},
		{"a review, by both", quoted(reviewType), index(quoted(reviewType)), "index: project\n", []string{"signer " + keyP256ID + " and the index project requires"}},
		{"two of them", quoted(reviewType) + ", " + quoted("https://example.com/attestation/scan/v1"), "", "", []string{reviewType, "scan/v1"}},
	} {
		fx := newRemoteFix(remoteText("acme/echo"))
		fx.record("kind: artifact\n", "kind: artifact\n"+c.record)
		fx.trustEdit = func(s string) string {
			// A second entry of the same key asks for nothing.
			second := "  - key: |\n" + indent(keyP256, 6) + "\n    ids: [acme/echo]\n    runtimes: [remote]\n"
			s = strings.Replace(s, "    runtimes: [remote]\n", "    runtimes: [remote]\n    requireAttestations: ["+c.signer+"]\n"+second, 1)
			return s + c.indexes
		}
		a, _ := fx.admit(t)
		got := slotFails(a.Gate, CheckTrust, "echo:e1")
		ok := len(got) == len(c.want)
		for i := 0; ok && i < len(got); i++ {
			ok = strings.HasPrefix(got[i], "required-attestation: ") && strings.Contains(got[i], c.want[i])
		}
		if !ok {
			t.Errorf("%s: check 5 gives %q, want %q", c.name, got, c.want)
		}
	}
	r := Record{Signer: Unsigned, Attestation: []byte("{}"), Attestations: []string{reviewType}}
	if got := r.attested(); got != nil {
		t.Errorf("an unsigned artifact has the verified attestations %q", got)
	}
}

// At install the gate judges the attestations that its caller verified, as boot then judges
// the record that install writes of them.
func TestToolboxGateReadsTheVerifiedAttestations(t *testing.T) {
	b := newBox(t)
	b.files["profiles/r/profile.yaml"] = &fstest.MapFile{Data: []byte("bundles: []")}
	tb := b.start(t, nil)
	pub, id := testKey()
	b.files["trust.yaml"] = &fstest.MapFile{Data: append([]byte("signers:\n  - key: |\n"+indent(pub, 6)+
		"\n    ids: [acme/*]\n    requireAttestations: [\""+reviewType+"\"]\n"), b.files["trust.yaml"].Data...)}
	pack, _, att, digest := artifact("acme/pack", "runtimes: []", "uses: -", "provides: -", "registers: -", "hooks: -", "configSchema: -", "durable: -", "requires: {definitions: {}}")
	q := launch.GateRequest{Entry: string(EntryInstall), Manifest: pack, Bundle: []byte("- insert:\n    - {id: own, plugin: t/store, enabled: false, roles: [api]}\n"),
		Attestation: att, Digest: digest, Signer: id, Home: "/h", Profile: "r"}
	for _, types := range [][]string{nil, {reviewType}} {
		q.Attestations = types
		v, err := tb.Gate(t.Context(), q)
		if denied := clauseOutcomes(v)["5 "+string(RuleRequired)] == launch.OutcomeDeny; err != nil || denied != (types == nil) {
			t.Errorf("attestations %q: %+v, %v", types, v, err)
		}
	}
	// The index that the spec came through is judged as that of a record (ADR-067 decision 19).
	b.files["trust.yaml"].Data = append([]byte("indexes: [{name: project, url: \"https://plugins.example.com/index.json\", key: release, ids: [acme/*]}]\n"), b.files["trust.yaml"].Data...)
	for index, want := range map[string]bool{"": false, "project": false, "gone": true} {
		q.Index = index
		v, err := tb.Gate(t.Context(), q)
		if denied := clauseOutcomes(v)["5 "+string(RuleIndex)] == launch.OutcomeDeny; err != nil || denied != want {
			t.Errorf("the index %q: %+v, %v", index, v, err)
		}
	}
}
