// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// Checks 3 and 9 on remote code (ADR-063 decisions 15, 16, 46 and 47; ADR-048 decisions
// 39 and 46): the clauses that each entry point evaluates on the manifest, and those it
// reports as not evaluated, with the reason.

// remoteServes is served data for the contribution-set clause: toy, marked contrib, with
// a hook marked remote and one that is not; probe, marked callback, with a key of each
// consumer class; plain, marked no; and loader with its sealed hook, which is not
// marked remote.
const remoteServes = `{toy: [{version: "0.1", suite: 1, remote: contrib, classes: {toy.store: {provider: open, consumer: open}},
    hooks: {toy/told: {stages: [early, late], access: open, remote: "yes"}, toy/quiet: {stages: [default], access: open, remote: "no"}}}],
  probe: [{version: "0.1", suite: 0, remote: callback, classes: {probe: {provider: open, consumer: open},
    probe.held: {provider: open, consumer: bound}, probe.vouched: {provider: open, consumer: signed}, probe.owned: {provider: bound, consumer: open}}}],
  metrics: [{version: "0.1", suite: 0, remote: callback, classes: {metrics: {provider: open, consumer: open}}}],
  plain: [{version: "0.1", suite: 0, remote: "no", classes: {plain: {provider: open, consumer: open}}}],
  loader: [{version: "0.1", suite: 0, remote: "no", classes: {loader: {provider: open, consumer: bound}},
    hooks: {loader/volatile-update: {stages: [default], access: sealed, remote: "no"}}}]}`

// remoteKernel is a kernel part of serves as the writer gives it (ADR-044 decision 35):
// logger, an open key, and registry, a bound one, with no mark and at no major, and
// internal/plugin, a hook of the kernel that is not marked remote.
const remoteKernel = `{keys: {logger: {provider: open, consumer: open}, registry: {provider: open, consumer: bound}},
    hooks: {internal/plugin: {stages: [default], access: sealed, remote: "no"}}}`

// gateAt admits the remote fixture at boot and runs the gate at entry on what boot read.
func (fx *remoteFix) gateAt(t testing.TB, entry Entry) GateResult {
	t.Helper()
	a, in := fx.admit(t)
	if entry == EntryBoot {
		return a.Gate
	}
	in.Entry = entry
	return GateWith(a.Comp, in)
}

// slotFails returns the failures of check n on row as "<rule>: <reason>".
func slotFails(g GateResult, n int, row string) []string {
	var out []string
	for _, f := range g.Slots[n-1].Fails {
		if f.Row == row {
			out = append(out, string(f.Rule)+": "+f.Reason)
		}
	}
	return out
}

// Every entry point but dist build evaluates the majors clause of check 3 and the
// contribution-set clause of check 9 on the manifest of a remote row: a
// requires.remoteProtocol that shares no major with serves.remoteProtocol is denied by
// check 3, with both lists. The digest and registration clauses of check 3 need a
// connection and are reported not evaluated, with the reason: no connection at plugin
// check, plugin gate --against and install, none in profile render, which dials no
// instance (ADR-063 decision 59), and at boot the handshake of the row inside the
// generation. The profile clause of check 9 is evaluated where a profile is composed, and
// plugin check and plugin gate --against hold none (ADR-065 decision 17). dist build evaluates neither check: a build list holds no remote code.
func TestChecks3And9AtEveryEntryPoint(t *testing.T) {
	entries := []Entry{EntryCheck, EntryOffline, EntryInstall, EntryInstallUsed, EntryRender, EntryBoot}
	for served, shown := range map[string]string{"[0]": "[0]", "[1, 2]": "[1 2]", "[]": "[]"} {
		fx := newRemoteFix(remoteText("acme/echo"))
		fx.dist.protocol = served
		for _, entry := range entries {
			g := fx.gateAt(t, entry)
			got := slotFails(g, CheckRemoteProto, "echo:e1")
			switch want := "remote-majors: row \"echo:e1\": the installed artifact acme/echo: requires.remoteProtocol [0] shares no major with " +
				"the majors " + shown + " that the distribution serves"; {
			case served == "[0]" && len(got) != 0:
				t.Errorf("%s, serves %s: check 3 denies %q", entry, served, got)
			case served != "[0]" && (len(got) != 1 || !strings.HasPrefix(got[0], want)):
				t.Errorf("%s, serves %s: check 3 gives %q, want %q", entry, served, got, want)
			}
			s3, s9 := g.Slots[CheckRemoteProto-1], g.Slots[CheckRemoteScope-1]
			if !s3.Evaluated || !s9.Evaluated {
				t.Errorf("%s: check 3 %+v, check 9 %+v, want both evaluated", entry, s3, s9)
				continue
			}
			conn := map[Entry]string{EntryRender: "no connection: aiopsctl dials no instance (ADR-063 decision 59)",
				EntryBoot: "at the handshake of each enabled remote row"}[entry]
			if conn == "" {
				conn = "no connection"
			}
			var profile []string
			if entry == EntryCheck || entry == EntryOffline {
				profile = []string{"profile: no profile"}
			}
			if len(s3.Clauses) != 2 || !strings.HasPrefix(s3.Clauses[0], "digest: "+conn) || !strings.HasPrefix(s3.Clauses[1], "registrations: "+conn) ||
				!slices.Equal(s9.Clauses, profile) {
				t.Errorf("%s: the clauses of check 3 %q and of check 9 %q", entry, s3.Clauses, s9.Clauses)
			}
		}
	}
	// dist build holds no remote code, and says so for both checks.
	g := GateWith(Composition{}, GateInput{Entry: EntryBuild, Dist: &Distribution{}})
	for _, n := range []int{CheckRemoteProto, CheckRemoteScope} {
		if s := g.Slots[n-1]; s.Evaluated || s.Reason != "a build list holds no remote code" {
			t.Errorf("dist build: check %d %+v", n, s)
		}
	}
	if lines := strings.Join(g.NotEvaluated(), "\n"); !strings.Contains(lines, "check 3 Remote protocol: not evaluated at dist build: a build list holds no remote code") ||
		!strings.Contains(lines, "check 9 Remote scope: not evaluated at dist build: a build list holds no remote code") {
		t.Errorf("dist build reports:\n%s", lines)
	}
}

// The contribution-set clause of check 9 reads a remote manifest against the marks and
// the key classes of serves, by the table of ADR-048 decision 39: it denies any
// provides entry; a registers entry whose key, at its major, is no key of a served
// definition marked contrib; a hooks entry on a hook that serves does not mark remote, a
// sealed hook of the loader and a hook of the kernel among them (ADR-034, its S2b part,
// case 12), each of a definition that requires.definitions names, as a generated
// manifest lists the definition of each of its hooks; and a uses entry that names a bound view, whose key has the consumer class
// bound or signed, or whose key, at its major, is no key of a definition marked
// callback, a built-in key of the kernel among them, unless registers lists that key and
// major (ADR-048 decision 46). The proxy builds no value for a stage that the hook does not have, for
// a need of metrics or tracer, which it answers itself, or for a want of a provider-bound key, so
// those are denied too: the row would be FAILED after its admission.
func TestCheck9JudgesTheContributionSet(t *testing.T) {
	for _, c := range []struct {
		name string
		set  []string
		want string // a part of the reason of the one denial, "" for none
	}{
		{"registers a contrib key", []string{"registers: [{key: toy.store, major: 0}]"}, ""},
		{"listens on a hook marked remote", []string{"hooks: [{hook: toy/told, stage: late}]", remoteToy}, ""},
		{"uses a callback key", []string{"uses: [{key: probe, major: 0, as: need}]"}, ""},
		{"wants a callback key", []string{"uses: [{key: probe, major: 0, as: want}]"}, ""},
		{"uses a key that it registers", []string{"registers: [{key: toy.store, major: 0}]", "uses: [{key: toy.store, major: 0, as: need}]"}, ""},
		{"provides", []string{"provides: [{key: toy.store, major: 0}]"}, "provides toy.store"},
		{"registers a key marked no", []string{"registers: [{key: plain, major: 0}]"}, "registers plain at major 0"},
		{"registers a callback key", []string{"registers: [{key: probe, major: 0}]"}, "registers probe at major 0"},
		{"registers an unserved major", []string{"registers: [{key: toy.store, major: 1}]"}, "registers toy.store at major 1"},
		{"registers an unknown key", []string{"registers: [{key: nowhere, major: 0}]"}, "registers nowhere at major 0"},
		{"a hook not marked remote", []string{"hooks: [{hook: toy/quiet, stage: default}]", remoteToy}, "listens on toy/quiet"},
		{"a sealed hook of the loader", []string{"hooks: [{hook: loader/volatile-update, stage: default}]",
			`requires: {remoteProtocol: [0], definitions: {loader: ["0.1"]}}`}, "listens on loader/volatile-update"},
		{"a hook of the kernel", []string{"hooks: [{hook: internal/plugin, stage: default}]"}, "listens on internal/plugin"},
		{"a bound view", []string{"uses: [{key: probe.Bound, major: 0, as: need}]"}, "uses probe.Bound, a bound view"},
		{"a consumer-bound key", []string{"uses: [{key: probe.held, major: 0, as: need}]"}, "uses probe.held, of the consumer class bound"},
		{"a signed key", []string{"uses: [{key: probe.vouched, major: 0, as: want}]"}, "uses probe.vouched, of the consumer class signed"},
		{"a key marked no", []string{"uses: [{key: plain, major: 0, as: need}]"}, "uses plain at major 0"},
		{"a contrib key not registered", []string{"uses: [{key: toy.store, major: 0, as: need}]"}, "uses toy.store at major 0"},
		{"a key of the kernel", []string{"uses: [{key: registry, major: 0, as: need}]"}, "uses registry, of the consumer class bound"},
		{"an open key of the kernel", []string{"uses: [{key: logger, major: 0, as: need}]"}, "uses logger at major 0"},
		{"a callback at another major", []string{"uses: [{key: probe, major: 1, as: need}]"}, "uses probe at major 1"},
		{"a stage that the hook does not have", []string{"hooks: [{hook: toy/told, stage: never}]", remoteToy}, "listens on toy/told at stage never"},
		{"needs what the proxy answers", []string{"uses: [{key: metrics, major: 0, as: need}]"}, "uses metrics as need"},
		{"wants what the proxy answers", []string{"uses: [{key: metrics, major: 0, as: want}]"}, ""},
		{"wants a provider-bound callback", []string{"uses: [{key: probe.owned, major: 0, as: want}]"}, "uses probe.owned as want"},
		{"needs a provider-bound callback", []string{"uses: [{key: probe.owned, major: 0, as: need}]"}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			fx := newRemoteFix(remoteText("acme/echo", c.set...))
			fx.dist.definitions, fx.dist.kernel = remoteServes, remoteKernel
			for _, entry := range []Entry{EntryBoot, EntryCheck, EntryRender} {
				got := slotFails(fx.gateAt(t, entry), CheckRemoteScope, "echo:e1")
				if c.want == "" && len(got) != 0 || c.want != "" && (len(got) != 1 || !strings.HasPrefix(got[0], "contribution-set: ") || !strings.Contains(got[0], c.want)) {
					t.Errorf("%s at %s: check 9 gives %q, want %q", c.name, entry, got, c.want)
				}
			}
		})
	}
}

// twoMajors serves toy at two majors: 0.1, which marks toy/told remote, and 1.0, which
// does not.
const twoMajors = `{toy: [{version: "0.1", suite: 1, remote: contrib, classes: {toy.store: {provider: open, consumer: open}},
    hooks: {toy/told: {stages: [early, late], access: open, remote: "yes"}}},
  {version: "1.0", suite: 1, remote: contrib, classes: {toy.store: {provider: open, consumer: open}},
    hooks: {toy/told: {stages: [early, late], access: open, remote: "no"}}}]}`

// A hooks entry names no major, so the contribution-set clause reads the mark of its hook
// at each served major that requires.definitions names, by the minor rule of check 2, as
// the handshake reads it at the major of the version that a listener names: a hook that
// only a major the manifest does not require marks remote is denied at every entry point
// (ADR-048 decision 39, decided under the owner's delegation of 2026-12-05).
func TestCheck9ReadsTheMarkOfAHookAtTheRequiredMajors(t *testing.T) {
	for _, c := range []struct {
		name, requires string
		denied         bool
	}{
		{"the required major marks it", `{toy: ["0.1"]}`, false},
		{"a major that the manifest does not require marks it", `{toy: ["1.0"]}`, true},
		{"the manifest requires no version of its definition", `{}`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			fx := newRemoteFix(remoteText("acme/echo", "hooks: [{hook: toy/told, stage: late}]", "requires: {remoteProtocol: [0], definitions: "+c.requires+"}"))
			fx.dist.definitions = twoMajors
			for _, entry := range []Entry{EntryBoot, EntryCheck, EntryRender} {
				got := slotFails(fx.gateAt(t, entry), CheckRemoteScope, "echo:e1")
				if c.denied && (len(got) != 1 || !strings.Contains(got[0], "listens on toy/told")) || !c.denied && len(got) != 0 {
					t.Errorf("%s at %s: check 9 gives %q", c.name, entry, got)
				}
			}
		})
	}
}

// Check 1 reads entrypoint at every entry point that reads a remote manifest: one that
// carries it is admitted at plugin check, plugin gate --against, install, boot and
// profile render. A manifest that lists inproc and remote together validates, and check
// 1 denies it at every entry point with the words of ADR-048 decision 45
// (08-profiles-roadmap-adrs.md:501).
func TestCheck1ReadsTheFieldsOfRemoteCode(t *testing.T) {
	entries := []Entry{EntryCheck, EntryOffline, EntryInstall, EntryRender, EntryBoot}
	t.Run("admitted at every entry point", func(t *testing.T) {
		m := withEntrypoint(remoteText("acme/echo"), "./echo-remote")
		for _, entry := range entries {
			fx := newRemoteFix(m)
			if got := slotFails(fx.gateAt(t, entry), CheckManifest, "echo:e1"); len(got) != 0 {
				t.Errorf("at %s: check 1 gives %q", entry, got)
			}
		}
	})
	t.Run("inproc with remote", func(t *testing.T) {
		dual := withEntrypoint(manifestText("o/plain", "runtimes: [inproc, remote]", `requires: {pluginApi: "0.1", remoteProtocol: [0], definitions: {}}`), "./plain")
		for _, mode := range modes {
			if _, err := ReadManifest("plugin.yaml", []byte(dual), mode); err != nil {
				t.Errorf("mode %d: %v", mode, err)
			}
		}
		for _, entry := range append(entries, EntryBuild) {
			fx := newGateFix()
			fx.in.Entry = entry
			fx.dist.plugins["o/plain"] = [2]string{dual, statementOf("o/plain@0.1.0", strings.TrimPrefix(digestOf([]byte(dual)), "sha256:"), "{}",
				`, "runtimes": ["inproc", "remote"]`)}
			if r := fx.run(t).Result(CheckManifest, "plain"); r.Status != StatusFail ||
				!strings.Contains(r.Reason, "runtimes lists inproc and remote together, a pair that no step serves yet (ADR-048 decision 45)") {
				t.Errorf("at %s: check 1 on plain gives %+v", entry, r)
			}
		}
	})
}

// The bundle of a remote artifact holds exactly one row, of its own plugin (ADR-047
// decision 27; ADR-063 decision 67). Check 8 denies a bundle with no row, one with a
// second row and one whose row is of another plugin, a first-party instantiable plugin
// among them, and names the rows: through the Gate of the toolbox at plugin check, which
// step 7 runs, at plugin gate --against and at install, and at boot and in profile render.
func TestCheck8HoldsARemoteBundleToOneRowOfItsOwn(t *testing.T) {
	b := newBox(t)
	b.extra["clean/profiles/p/profile.yaml"] = &fstest.MapFile{Data: []byte("bundles: [b]")}
	b.extra["clean/bundles/b/bundle.yaml"] = &fstest.MapFile{Data: []byte(boxBundle)}
	tb := b.start(t, nil)
	inst := manifestText("aiops/inst", "instantiable: true", "registers: [{key: toy.store, major: 0}]", remoteToy)
	inst = strings.Replace(inst, "{remoteProtocol: [0],", `{pluginApi: "0.1",`, 1)
	own := "- insert:\n    - {id: e1, plugin: acme/echo, roles: [api], enabled: false}\n"
	for _, c := range []struct {
		name, bundle string
		names        []string // what each denial names; nil for none
	}{
		{"one row of its own", own, nil},
		{"no row", "[]\n", []string{"acme/echo", "no row"}},
		{"a second row", own + "    - {id: e2, plugin: acme/echo, roles: [api], enabled: false}\n", []string{"e1", "e2"}},
		{"a row of another plugin", "- insert:\n    - {id: e1, plugin: aiops/inst, roles: [api], enabled: false}\n", []string{"e1", "aiops/inst"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			check := func(where string, reasons []string) {
				var ours []string
				for _, r := range reasons {
					if strings.Contains(r, "ADR-047 decision 27") {
						ours = append(ours, r)
					}
				}
				if (len(ours) > 0) != (c.names != nil) {
					t.Errorf("%s at %s: check 8 denies %q", c.name, where, reasons)
				}
				for _, r := range ours {
					for _, n := range c.names {
						if !strings.Contains(r, n) {
							t.Errorf("%s at %s: the denial %q does not name %s", c.name, where, r, n)
						}
					}
				}
			}
			man, _, att, digest := artifact("acme/echo", "runtimes: [remote]", "requires: {remoteProtocol: [0], definitions: {}}")
			for _, q := range []launch.GateRequest{
				{Entry: string(EntryCheck), Manifest: man, Bundle: []byte(c.bundle), Attestation: att, Digest: digest, Signer: "throwaway"},
				{Entry: string(EntryOffline), Manifest: man, Bundle: []byte(c.bundle), Attestation: att, Digest: digest, Against: b.opt.Signed},
				{Entry: string(EntryInstall), Manifest: man, Bundle: []byte(c.bundle), Attestation: att, Digest: digest, Signer: Unsigned, Home: "/x/clean", Profile: "p"},
			} {
				v, err := tb.Gate(t.Context(), q)
				if err != nil {
					t.Fatal(err)
				}
				var reasons []string
				for _, cl := range v.Clauses {
					if cl.Check == CheckLayerRules && cl.Outcome == launch.OutcomeDeny {
						reasons = append(reasons, cl.Reason)
					}
				}
				check(q.Entry, reasons)
			}
			for _, entry := range []Entry{EntryBoot, EntryRender} {
				fx := newRemoteFix(remoteText("acme/echo"))
				fx.dist.add(inst, `{"toy": {"version": "0.1", "suite": 1}}`)
				fx.digest, fx.patch = installRemote(fx.home, remoteText("acme/echo"), c.bundle), ""
				g := fx.gateAt(t, entry)
				var reasons []string
				for _, f := range g.Slots[CheckLayerRules-1].Fails {
					reasons = append(reasons, f.Reason)
				}
				check(string(entry), reasons)
			}
		})
	}
}

// At plugin check, plugin gate --against and install, through the toolbox, the verdict
// on a remote artifact denies with check 3 a requires.remoteProtocol that shares no major
// with the signed manifest, and with check 9 a declaration outside the contribution set,
// and lists the digest and registration clauses as not evaluated, and the profile clause
// where no profile is composed.
func TestToolboxGateJudgesRemoteCode(t *testing.T) {
	b := newBox(t)
	b.extra["clean/profiles/p/profile.yaml"] = &fstest.MapFile{Data: []byte("bundles: [b]")}
	b.extra["clean/bundles/b/bundle.yaml"] = &fstest.MapFile{Data: []byte(boxBundle)}
	tb := b.start(t, nil)
	own := []byte("- insert:\n    - {id: echo, plugin: acme/echo, enabled: false, roles: [api]}\n")
	for _, c := range []struct {
		name string
		set  []string
		want string
	}{
		{"another major", []string{"runtimes: [remote]", "requires: {remoteProtocol: [1], definitions: {}}"}, "3 remote-majors"},
		{"a provided key", []string{"runtimes: [remote]", "requires: {remoteProtocol: [0], definitions: {}}", "provides: [{key: t.k, major: 0}]"}, "9 contribution-set"},
	} {
		man, _, att, digest := artifact("acme/echo", c.set...)
		for _, q := range []launch.GateRequest{
			{Entry: string(EntryCheck), Manifest: man, Bundle: own, Attestation: att, Digest: digest, Signer: "throwaway"},
			{Entry: string(EntryOffline), Manifest: man, Bundle: own, Attestation: att, Digest: digest, Against: b.opt.Signed},
			{Entry: string(EntryInstall), Manifest: man, Bundle: own, Attestation: att, Digest: digest, Signer: Unsigned, Home: "/x/clean", Profile: "p"},
		} {
			v, err := tb.Gate(t.Context(), q)
			got := clauseOutcomes(v)
			if err != nil || got[c.want] != launch.OutcomeDeny || got["3 digest"] != launch.OutcomeNotEvaluated ||
				got["3 registrations"] != launch.OutcomeNotEvaluated || (got["9 profile"] == launch.OutcomeNotEvaluated) != (q.Entry != string(EntryInstall)) {
				t.Errorf("%s at %s: %v, %v; want %s denied and the clauses of a connection, and of a profile where there is none, not evaluated", c.name, q.Entry, got, err, c.want)
			}
		}
	}
}
