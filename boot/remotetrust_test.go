package boot

import (
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The trust clauses on a remote row at boot that read what the home already holds
// (ADR-020 decisions 32, 35, 38 and 45; ADR-063 decision 30, its note of 2026-12-05).

// reinstall replaces the remote artifact of the fixture with one of the plugin id id,
// whose bundle inserts the row e1 of the group of its name, signed by keyP256ID.
func (fx *remoteFix) reinstall(id string, set ...string) {
	_, name, _ := strings.Cut(id, "/")
	fx.home["profiles/p/profile.yaml"].Data = []byte("bundles: [b, " + id + "]")
	fx.patch = "- {id: " + name + ":e1, enabled: true}\n"
	fx.digest = installRemote(fx.home, remoteText(id, set...), strings.Replace(remoteBundle, "acme/echo", id, 1))
}

// record rewrites the record of the fixture's artifact.
func (fx *remoteFix) record(old, new string) {
	f := fx.home["verified/"+strings.Replace(fx.digest, ":", "-", 1)+"/record.yaml"]
	f.Data = []byte(strings.Replace(string(f.Data), old, new, 1))
}

// gateWith admits the fixture at boot and runs the gate again with edit applied to what
// boot read.
func (fx *remoteFix) gateWith(t testing.TB, edit func(in *GateInput)) GateResult {
	t.Helper()
	a, in := fx.admit(t)
	edit(&in)
	return GateWith(a.Comp, in)
}

// Check 5 at boot on a remote row: its record names a signer that trust.yaml lists for its
// id and the runtime remote, or, under a reserved owner, which no entry of trust.yaml can
// name, the release key that the binary carries, so that a record of it written at its
// digest passes the signer clause (ADR-020 decision 38; 08-profiles-roadmap-adrs.md:503),
// and a listed key that is no release key is denied, under aiops/ and under contrib/; a
// record whose runtimes differ from the kept manifest is denied; and a record that
// names the signer unsigned is denied even where allowUnsigned lists the id, which does
// not cover remote code (ADR-020 decision 45). A row whose files the home holds as
// install writes them, its record, lock entry, kept files and trust.yaml entry, is
// admitted with every check evaluated, given the module tie of the binary.
func TestTheTrustClausesOfARemoteRowAtBoot(t *testing.T) {
	marks := expectfail.Set{
		"a record under aiops/ signed by the release key": "the signer clause of check 5 takes no release key for an id that trust.yaml cannot name",
		"unsigned, and listed by allowUnsigned":           "allowUnsigned admits a remote record that names the signer unsigned",
	}
	for _, c := range []struct {
		name string
		edit func(fx *remoteFix)
		in   func(in *GateInput)
		row  string
		want string // a part of the reason of the one denial of check 5 on row, "" for none
	}{
		{"a record under aiops/ signed by the release key", func(fx *remoteFix) { fx.reinstall("aiops/far") },
			func(in *GateInput) { in.ReleaseKey = keyP256ID }, "far:e1", ""},
		{"a record under aiops/ signed by a listed key that is no release key", func(fx *remoteFix) { fx.reinstall("aiops/far") },
			func(in *GateInput) { in.ReleaseKey = "another" }, "far:e1", "is not the release key the binary carries"},
		{"a record under contrib/ signed by a listed key that is no release key", func(fx *remoteFix) { fx.reinstall("contrib/far") },
			func(in *GateInput) { in.ReleaseKey = "another" }, "far:e1", "is not the release key the binary carries"},
		{"a record under aiops/ and no release key", func(fx *remoteFix) { fx.reinstall("aiops/far") },
			func(*GateInput) {}, "far:e1", "is not the release key the binary carries"},
		{"a record whose runtimes differ from the kept manifest", func(fx *remoteFix) { fx.record("runtimes: [remote]", "runtimes: []") },
			func(*GateInput) {}, "echo:e1", "vouches for acme/echo@0.1.0 [], and the kept manifest is acme/echo@0.1.0 [remote]"},
		{"unsigned, and listed by allowUnsigned", func(fx *remoteFix) {
			fx.record("signer: "+keyP256ID, "signer: unsigned")
			fx.trustEdit = func(s string) string { return s + "allowUnsigned: [acme/echo]\n" }
		}, func(*GateInput) {}, "echo:e1", "allowUnsigned, which lists acme/echo, does not cover remote code"},
		{"unsigned, and not listed", func(fx *remoteFix) { fx.record("signer: "+keyP256ID, "signer: unsigned") },
			func(*GateInput) {}, "echo:e1", "allowUnsigned does not list acme/echo"},
	} {
		marks.Run(t, c.name, func(t testing.TB) {
			fx := newRemoteFix(remoteText("acme/echo"))
			c.edit(fx)
			got := slotFails(fx.gateWith(t, c.in), CheckTrust, c.row)
			if c.want == "" && len(got) != 0 || c.want != "" && (len(got) != 1 || !strings.HasPrefix(got[0], "signer: ") && !strings.HasPrefix(got[0], "record: ") ||
				!strings.Contains(got[0], c.want)) {
				t.Errorf("%s: check 5 gives %q, want %q", c.name, got, c.want)
			}
		})
	}
	fx := newRemoteFix(remoteText("acme/echo"))
	g := fx.gateWith(t, func(in *GateInput) { in.Tie, _ = tieModules(*in.Dist, testBuildInfo()) })
	if lines := gateLines(g); len(lines) != 0 || !g.Pass {
		t.Errorf("a row whose files the home holds as install writes them: %q", lines)
	}
	for _, s := range g.Slots {
		if !s.Evaluated || len(s.Open) != 0 || len(s.Clauses) != 0 && s.N != CheckRemoteProto && s.N != CheckRemoteScope {
			t.Errorf("check %d at boot: %+v; want it evaluated with no clause left but those that need a connection or tenants", s.N, s)
		}
	}
}

// Check 7 on a remote row that listens on a hook of the access class signed, marked
// remote: admitted when the entry of trust.yaml that covers its recorded signer for the
// id and the runtime remote names the hook in its signed list; denied when the entry
// does not name it, and when the signer is recorded unsigned, which is never trusted for
// one (ADR-020 decisions 7, 8 and 35).
func TestTheSignedClauseOnARemoteListener(t *testing.T) {
	signedServes := `{probe: [{version: "0.1", suite: 0, remote: callback, classes: {probe: {provider: open, consumer: open}},
    hooks: {probe/seen: {stages: [default], access: open, remote: "yes"}, probe/signed: {stages: [default], access: signed, remote: "yes"}}}],
  toy: [{version: "0.1", suite: 1, remote: contrib, classes: {toy.store: {provider: open, consumer: open}}}]}`
	for _, c := range []struct {
		name     string
		signed   string // the signed list of the signer's entry
		unsigned bool
		want     bool // a denial of check 7
	}{
		{"named in the signed list", "[probe/signed]", false, false},
		{"not named", "[probe/seen]", false, true},
		{"recorded unsigned", "[probe/signed]", true, true},
	} {
		fx := newRemoteFix(remoteText("acme/echo", "hooks: [{hook: probe/signed, stage: default}]", `requires: {remoteProtocol: [0], definitions: {probe: ["0.1"]}}`))
		fx.dist.definitions = signedServes
		fx.home["verified/"+strings.Replace(fx.digest, ":", "-", 1)+"/attestation.json"].Data = []byte(statementOf("acme/echo@0.1.0",
			strings.TrimPrefix(fx.digest, "sha256:"), `{"probe": {"version": "0.1"}}`, ""))
		fx.trustEdit = func(s string) string {
			return strings.Replace(s, "    runtimes: [remote]\n", "    runtimes: [remote]\n    signed: "+c.signed+"\n", 1)
		}
		if c.unsigned {
			fx.record("signer: "+keyP256ID, "signer: unsigned")
			edit := fx.trustEdit
			fx.trustEdit = func(s string) string { return edit(s) + "allowUnsigned: [acme/echo]\n" }
		}
		a, _ := fx.admit(t)
		got := slotFails(a.Gate, CheckKeyHookClass, "echo:e1")
		if c.want != (len(got) == 1 && strings.Contains(got[0], "uses probe/signed of the signed class")) || !c.want && len(gateLines(a.Gate)) != 0 {
			t.Errorf("%s: check 7 gives %q, the gate %q", c.name, got, gateLines(a.Gate))
		}
	}
}

// A remote row whose signer entry loses the runtime remote is denied with check 5 at the
// next boot: its record is not touched, and no value of it is built, so no dial is made
// (ADR-020 decisions 32 and 38).
func TestARemoteRowWhoseSignerLosesRemoteBuildsNoValue(t *testing.T) {
	r := newRemoteRun(t, remoteRunBundle)
	d := r.install()
	rec := "verified/" + strings.Replace(d, ":", "-", 1) + "/record.yaml"
	before := string(r.files[rec].Data)
	r.sign()
	trustRemote(r.files, "inproc")
	done := make(chan int, 1)
	go func() { done <- Run(t.Context(), r.opt) }()
	r.waitReady(t, done)
	r.mu.Lock()
	built := len(r.manifests)
	r.mu.Unlock()
	if built != 0 || string(r.files[rec].Data) != before || !strings.Contains(r.errb.String(), `row "echo:e1" detached as disabled: gate check 5 (Trust), rule signer`) {
		t.Errorf("built %d values, record changed %v; stderr:\n%s", built, string(r.files[rec].Data) != before, r.errb.String())
	}
	if code := stopAndWait(t, r.fixture, done); code != ExitOK {
		t.Fatalf("exit %d, stderr:\n%s", code, r.errb.String())
	}
}
