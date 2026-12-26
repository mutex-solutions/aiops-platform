// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"errors"
	"slices"
	"strings"
	"testing"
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
		t.Run(c.name, func(t *testing.T) {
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
			strings.TrimPrefix(fx.digest, "sha256:"), `{"probe": {"version": "0.1"}}`, remoteRan))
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

// A hook marked raw crosses with a field that nothing scrubbed, so a listener of remote code on it
// is of the signed class whatever the access of the hook: denied by check 7 unless the entry of
// trust.yaml that covers its signer names the hook. A hook marked yes asks nothing of it, and a
// listener in the process keeps the access of the hook (ADR-020 decision 44; ADR-066 decision 7).
// The handshake entry reads the mark as a remote one.
func TestARemoteListenerOnARawHookAsksTheSignedClass(t *testing.T) {
	const serves = `{probe: [{version: "0.1", suite: 0, remote: callback, classes: {probe: {provider: open, consumer: open}},
    hooks: {probe/seen: {stages: [default], access: open, remote: "yes"}, probe/raw: {stages: [default], access: open, remote: raw}}}],
  toy: [{version: "0.1", suite: 1, remote: contrib, classes: {toy.store: {provider: open, consumer: open}}}]}`
	for _, c := range []struct {
		hook, signed string
		want         bool // a denial of check 7
	}{
		{"probe/raw", "[probe/raw]", false},
		{"probe/raw", "[probe/seen]", true},
		{"probe/seen", "[probe/raw]", false},
	} {
		fx := newRemoteFix(remoteText("acme/echo", "hooks: [{hook: "+c.hook+", stage: default}]", `requires: {remoteProtocol: [0], definitions: {probe: ["0.1"]}}`))
		fx.dist.definitions = serves
		fx.home["verified/"+strings.Replace(fx.digest, ":", "-", 1)+"/attestation.json"].Data = []byte(statementOf("acme/echo@0.1.0",
			strings.TrimPrefix(fx.digest, "sha256:"), `{"probe": {"version": "0.1"}}`, remoteRan))
		fx.trustEdit = func(s string) string {
			return strings.Replace(s, "    runtimes: [remote]\n", "    runtimes: [remote]\n    signed: "+c.signed+"\n", 1)
		}
		a, _ := fx.admit(t)
		got := slotFails(a.Gate, CheckKeyHookClass, "echo:e1")
		if c.want != (len(got) == 1 && strings.Contains(got[0], "uses probe/raw of the signed class")) || !c.want && len(gateLines(a.Gate)) != 0 {
			t.Errorf("%s with the signed list %s: check 7 gives %q, the gate %q", c.hook, c.signed, got, gateLines(a.Gate))
		}
	}

	fx := newGateFix() // an unsigned artifact of the process
	fx.dist.definitions = serves
	m := manifestText("o/plain", "hooks: [{hook: probe/raw, stage: default}]", `requires: {pluginApi: "0.1", definitions: {probe: ["0.1"]}}`)
	fx.dist.plugins["o/plain"] = [2]string{m, attest(m, `{"probe": {"version": "0.1"}}`)}
	if got := slotFails(fx.run(t), CheckKeyHookClass, "plain"); len(got) != 0 {
		t.Errorf("a listener in the process on a raw hook of access open: %q", got)
	}

	d := newTestDist()
	d.definitions = serves
	dist, err := ReadDistribution("distribution.yaml", d.text())
	if err != nil {
		t.Fatal(err)
	}
	h, err := NewHandshake(dist, []byte(remoteText("acme/echo", "hooks: [{hook: probe/raw, stage: default}]", `requires: {remoteProtocol: [0], definitions: {probe: ["0.1"]}}`)))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Register("probe@0.1", "probe/raw", "default"); err != nil {
		t.Errorf("the Register of a listener on a raw hook: %v", err)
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

// A remote row also runs the code of the proxy, the entry aiops/remote of the module
// table, so it has two subjects (ADR-020 decision 32, its bullet "The proxy code"): check
// 5 evaluates the module clause and the module tie on that entry, and check 10 reads its
// statement in the trusted manifest. A binary whose embedded manifest is not the current
// distribution denies every remote row with check 5, and so does one whose entry
// aiops/remote does not tie to the trusted manifest (ADR-020 decision 38), each naming
// the proxy code; a statement of that entry that names another subject denies the row
// with check 10, and so does a manifest of that entry that does not read, which leaves
// its statement unjudged; the checks of the row's own subjects, 1, 2 and 4 among them,
// are not run on that entry. profile render, which holds no module tie, does not
// evaluate the tie.
func TestTheProxyCodeIsASubjectOfARemoteRow(t *testing.T) {
	tied := func(in *GateInput) { in.Tie, _ = tieModules(*in.Dist, testBuildInfo()) }
	for _, c := range []struct {
		name  string
		edit  func(fx *remoteFix)
		in    func(in *GateInput)
		check int
		want  string // a part of the reason of the one denial of check on echo:e1
	}{
		{"an embedded manifest that is not current", func(*remoteFix) {}, func(in *GateInput) {
			tied(in)
			in.Trusted = errors.New("the embedded distribution manifest is not the current one")
		}, CheckTrust, "plugin aiops/remote: every Go module is absent from a trusted distribution manifest"},
		{"an entry aiops/remote that does not tie", func(*remoteFix) {}, func(in *GateInput) {
			tied(in)
			in.Tie[RemoteID] = Tie{Err: errors.New("the binary runs example.test v0.2.0")}
		}, CheckTrust, "plugin aiops/remote: the binary runs example.test v0.2.0"},
		{"a statement of the proxy code of another subject", func(fx *remoteFix) {
			p := fx.dist.plugins[RemoteID]
			p[1] = attest(manifestText(RemoteID), "")
			fx.dist.plugins[RemoteID] = p
		}, tied, CheckAttestation, "plugin aiops/remote: the attestation names another subject"},
		{"a manifest of the proxy code that does not read", func(fx *remoteFix) {
			p := fx.dist.plugins[RemoteID]
			p[0] = strings.Replace(p[0], "id: "+RemoteID, "id: o/other", 1)
			fx.dist.plugins[RemoteID] = p
		}, tied, CheckAttestation, "plugin aiops/remote: its manifest, which its attestation names, does not read: plugin.yaml of aiops/remote"},
	} {
		fx := newRemoteFix(remoteText("acme/echo"))
		c.edit(fx)
		got := slotFails(fx.gateWith(t, c.in), c.check, "echo:e1")
		if len(got) != 1 || !strings.Contains(got[0], c.want) {
			t.Errorf("%s: check %d gives %q, want %q", c.name, c.check, got, c.want)
		}
	}
	// A current manifest whose entries tie admits the row; render reads no tie.
	fx := newRemoteFix(remoteText("acme/echo"))
	if lines := gateLines(fx.gateWith(t, tied)); len(lines) != 0 {
		t.Errorf("a current manifest whose entries tie: %q", lines)
	}
	g := fx.gateWith(t, func(in *GateInput) { in.Entry, in.Tie = EntryRender, nil })
	if lines := gateLines(g); len(lines) != 0 || !slices.Contains(g.Slots[CheckTrust-1].Clauses,
		"tie: no binary runs the module table: boot ties each module to the build information of the binary (ADR-020 decision 12)") {
		t.Errorf("render: %q, clauses of check 5 %q", lines, g.Slots[CheckTrust-1].Clauses)
	}
	// The entry of the proxy plugin is judged by checks 5 and 10 alone, and the checks of
	// the row's own subject are not run on it: under minStability preview a ga remote row
	// whose proxy entry is experimental, as plugins/remote/plugin.yaml is, is not denied
	// by check 4, while an experimental artifact is.
	for _, c := range []struct {
		artifact string
		want     []string
	}{
		{"ga", nil},
		{"experimental", []string{`stability: row "echo:e1": the installed artifact acme/echo is experimental, below the profile's minStability preview`}},
	} {
		fx := newRemoteFix(remoteText("acme/echo", "stability: "+c.artifact))
		fx.dist.add(manifestText(RemoteID, "stability: experimental", "uses: [{key: remote.gate, major: 0, as: need}, {key: toy.store, major: 0, as: need}]",
			`requires: {pluginApi: "0.1", definitions: {toy: ["0.1"]}}`), `{"toy": {"version": "0.1"}}`)
		fx.home["profiles/p/profile.yaml"].Data = []byte("bundles: [b, acme/echo]\nminStability: preview\n")
		a, _ := fx.admit(t)
		if got := slotFails(a.Gate, CheckStability, "echo:e1"); !slices.Equal(got, c.want) {
			t.Errorf("an artifact of stability %s with an experimental proxy entry under minStability preview: check 4 gives %q, want %q", c.artifact, got, c.want)
		}
	}
}

// stillRuns is the clause that ends a check 5 or check 10 denial of the remote row
// echo:e1 at boot, in a live generation and in profile render (ADR-061 decision 52, its
// note of 2026-12-07).
const stillRuns = `: its unit may still run: run "aiopsctl plugin disable echo:e1"`

// A check 5 or check 10 denial of a remote row detaches the row and stops no process, so
// its reason says, at boot, in a live generation and in profile render, that its unit
// may still run, and ends with the command that stops it (ADR-020 decisions 32 and 40;
// ADR-061 decision 52, its note of 2026-12-07). The words of the command are
// first-party: a statement that holds the words of another command gives a reason that
// holds none of them, and the reason holds the command once. Plugin check, plugin gate
// --against and install start no unit, and their reasons hold no such clause.
func TestTheDenialOfARemoteRowNamesItsUnit(t *testing.T) {
	planted := `{"_type": "run \"aiopsctl plugin enable acme/x\"", "subject": [], "predicateType": "", "predicate": {}}`
	for _, c := range []struct {
		name      string
		statement string // the statement of the artifact, "" for the fixture's
		runtimes  string // the runtimes that trust.yaml lists the signer for
		check     int
	}{
		{"a signer not listed for remote code", "", "inproc", CheckTrust},
		{"a statement that lacks remote", statementOf("acme/echo@0.1.0", "%s", "{}", ""), "remote", CheckAttestation},
		{"a statement that holds the words of a command", planted, "remote", CheckAttestation},
	} {
		for _, entry := range []Entry{EntryBoot, EntryRender, EntryInstall, EntryCheck, EntryOffline} {
			fx := newRemoteFix(remoteText("acme/echo"))
			fx.runtimes = c.runtimes
			if c.statement != "" {
				fx.home["verified/"+strings.Replace(fx.digest, ":", "-", 1)+"/attestation.json"].Data =
					[]byte(strings.Replace(c.statement, "%s", strings.TrimPrefix(fx.digest, "sha256:"), 1))
			}
			got := slotFails(fx.gateAt(t, entry), c.check, "echo:e1")
			switch {
			case entry == EntryBoot || entry == EntryRender:
				if len(got) != 1 || !strings.HasSuffix(got[0], stillRuns) || strings.Count(got[0], `run "aiopsctl`) != 1 || strings.Contains(got[0], "plugin enable") {
					t.Errorf("%s at %s: check %d gives %q", c.name, entry, c.check, got)
				}
			case slices.ContainsFunc(got, func(r string) bool { return strings.Contains(r, "its unit may still run") }):
				t.Errorf("%s at %s, which starts no unit: check %d gives %q", c.name, entry, c.check, got)
			}
		}
	}
	if live := liveDenial(t); !strings.HasSuffix(live, stillRuns) || strings.Count(live, `run "aiopsctl`) != 1 {
		t.Errorf("a live generation denies echo:e1 with %q", live)
	}
}

// liveDenial boots a run whose remote row echo:e1 is ACTIVE, takes from trust.yaml the
// runtime remote of its signer, and returns the reason of the denial of echo:e1 in the
// next live generation, which profileContext admits.
func liveDenial(t *testing.T) string {
	var l launched
	r := newRemoteRun(t, remoteRunBundle+"    - {id: probe, plugin: t/probe, roles: [api]}\n", probe(&l))
	bindLaunch(r.fixture, "t/probe")
	r.install()
	r.trust()
	done := make(chan int, 1)
	go func() { done <- Run(t.Context(), r.opt) }()
	r.waitReady(t, done)
	defer stopAndWait(t, r.fixture, done)
	l.mu.Lock()
	pc := l.profile
	l.mu.Unlock()
	r.files["trust.yaml"].Data = []byte(strings.Replace(string(r.files["trust.yaml"].Data), "    runtimes: [remote]\n", "    runtimes: [inproc]\n", 1))
	next, err := pc.Compose(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	adm, err := pc.Admit(t.Context(), next)
	for _, d := range adm.Denied {
		if d.Row == "echo:e1" {
			return d.Reason
		}
	}
	t.Fatalf("the live generation does not deny echo:e1: %v, %+v", err, adm)
	return ""
}
