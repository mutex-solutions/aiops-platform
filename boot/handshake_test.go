// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"errors"
	"strings"
	"testing"
)

// The handshake entry of the gate (ADR-063 decisions 15, 16 and 57; ADR-041 decisions 7,
// 11, 13, 14 and 19): every clause of checks 3 and 9 on what a connection brings, against
// the served data of the signed distribution manifest and the plugin.yaml that install
// kept, at the digest that the generation pins.

// handshakeServes adds to remoteServes a second registry marked contrib and a second
// definition marked callback, which the kept manifest of the tests does not name.
const handshakeServes = `{toy: [{version: "0.1", suite: 1, remote: contrib, classes: {toy.store: {provider: open, consumer: open}},
    hooks: {toy/told: {stages: [early, late], access: open, remote: "yes"}, toy/quiet: {stages: [default], access: open, remote: "no"}}}],
  extra: [{version: "0.1", suite: 0, remote: contrib, classes: {extra: {provider: open, consumer: open}}}],
  probe: [{version: "0.1", suite: 0, remote: callback, classes: {probe: {provider: open, consumer: open}}}],
  other: [{version: "0.1", suite: 0, remote: callback, classes: {other: {provider: open, consumer: open}}}],
  plain: [{version: "0.1", suite: 0, remote: "no", classes: {plain: {provider: open, consumer: open}}}],
  stable: [{version: "1.2", suite: 0, remote: callback, classes: {stable: {provider: open, consumer: open}}}]}`

// handshakeKept is the kept plugin.yaml of the remote row: it registers with toy, listens
// on toy/told at late and calls back probe and stable.
func handshakeKept() string {
	return remoteText("acme/echo", "registers: [{key: toy.store, major: 0}]", "hooks: [{hook: toy/told, stage: late}]",
		"uses: [{key: probe, major: 0, as: need}, {key: stable, major: 1, as: want}, {key: toy.store, major: 0, as: need}]",
		`requires: {remoteProtocol: [0], definitions: {probe: ["0.1"], stable: ["1.2"], toy: ["0.1"]}}`)
}

func newHandshake(t testing.TB) *Handshake {
	t.Helper()
	d := newTestDist()
	d.definitions = handshakeServes
	dist, err := ReadDistribution("distribution.yaml", d.text())
	if err != nil {
		t.Fatal(err)
	}
	h, err := NewHandshake(dist, []byte(handshakeKept()))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// denies reports whether err denies with check, whose reason holds want and none of the
// texts that the peer sent, sent.
func denies(err error, check int, want string, sent ...string) bool {
	var d interface{ GateCheck() int }
	if !errors.As(err, &d) || d.GateCheck() != check || !strings.Contains(err.Error(), want) {
		return false
	}
	for _, s := range sent {
		if s != "" && strings.Contains(err.Error(), s) {
			return false
		}
	}
	return true
}

// The verdict on the two Hello lists and Identify: no common major is denied by check 3
// with both lists; a manifest digest other than the SHA-256 of the kept plugin.yaml is
// denied by check 3, naming the digest of the kept file; and so is each definition
// version of Identify that serves does not hold, at major 0 the exact minor where the
// served major carries no compatibleFrom (TestHandshakeReadsCompatibleFrom holds one that
// does), at a stable major a served minor at least the one named (07-c4-plugin-sdk.md:552
// and 1129), and a name that is no definition version. A denial's reason holds nothing that the peer sent but
// numbers (ADR-061 decisions 52 and 61).
func TestHandshakeVerdict(t *testing.T) {
	h := newHandshake(t)
	kept := digestOf([]byte(handshakeKept()))
	defs := []string{"probe@0.1", "stable@1.0", "toy@0.1"}
	if err := h.Verdict([]uint32{0}, []uint32{0, 3}, kept, defs); err != nil {
		t.Errorf("an admitted handshake: %v", err)
	}
	if err := h.Verdict([]uint32{0}, []uint32{1, 2}, kept, defs); !denies(err, CheckRemoteProto, "[1 2]") || !strings.Contains(err.Error(), "[0]") {
		t.Errorf("no common major: %v", err)
	}
	other := "sha256:" + strings.Repeat("ab", 32)
	if err := h.Verdict([]uint32{0}, []uint32{0}, other, defs); !denies(err, CheckRemoteProto, kept, other) {
		t.Errorf("another digest: %v", err)
	}
	for _, c := range []struct{ def, want, sent string }{
		{"toy@0.2", "toy at 0.2", ""},
		{"stable@1.3", "stable at 1.3", ""},
		{"stable@2.0", "stable at 2.0", ""},
		{"nothere@0.1", "at 0.1", "nothere"},
		{"toy", "entry 3 of Identify.definitions", "toy"},
		{"<b>@x.y", "entry 3 of Identify.definitions", "<b>"},
	} {
		if err := h.Verdict([]uint32{0}, []uint32{0}, kept, []string{"probe@0.1", "toy@0.1", c.def}); !denies(err, CheckRemoteProto, c.want, c.sent) {
			t.Errorf("Identify.definitions %q: %v, want check 3 with %q", c.def, err, c.want)
		}
	}
}

// Each Register is judged against serves and the kept manifest: a definition version
// that serves does not hold is denied by check 3; a contribution to a registry not marked
// contrib, or outside registers, and a listener on a hook that the definition named does
// not own marked remote, or that hooks does not declare at that stage, by check 9. Each
// callback likewise: an unserved version by check 3, a definition not marked callback or
// not in uses by check 9 (ADR-041 decision 13).
func TestHandshakeRegistersAndCallbacks(t *testing.T) {
	h := newHandshake(t)
	for _, c := range []struct {
		name                    string
		definition, hook, stage string
		check                   int
		want                    string
	}{
		{"a contribution", "toy@0.1", "", "", 0, ""},
		{"a listener", "toy@0.1", "toy/told", "late", 0, ""},
		{"an unserved version", "toy@0.3", "", "", CheckRemoteProto, "toy at 0.3"},
		{"a listener of an unserved version", "toy@0.3", "toy/told", "late", CheckRemoteProto, "toy at 0.3"},
		{"a registry not marked contrib", "plain@0.1", "", "", CheckRemoteScope, "plain at 0.1, which is not marked contrib"},
		{"a callback definition", "probe@0.1", "", "", CheckRemoteScope, "probe at 0.1, which is not marked contrib"},
		{"a registry outside registers", "extra@0.1", "", "", CheckRemoteScope, "registers lists no key of extra at 0.1"},
		{"a hook not marked remote", "toy@0.1", "toy/quiet", "default", CheckRemoteScope, "a hook that toy at 0.1 does not own marked remote"},
		{"a hook of another definition", "probe@0.1", "toy/told", "late", CheckRemoteScope, "a hook that probe at 0.1 does not own marked remote"},
		{"a stage that hooks does not declare", "toy@0.1", "toy/told", "early", CheckRemoteScope, "hooks of the kept manifest do not declare it at that stage"},
	} {
		err := h.Register(c.definition, c.hook, c.stage)
		if c.check == 0 && err != nil || c.check != 0 && !denies(err, c.check, c.want) {
			t.Errorf("%s: %v, want check %d with %q", c.name, err, c.check, c.want)
		}
	}
	if err := h.Register("nothere@0.1", "evil/hook", "x"); !denies(err, CheckRemoteProto, "at 0.1", "nothere", "evil") {
		t.Errorf("a registration of a definition that serves does not hold: %v", err)
	}
	if err := h.Register("toy@0.1", "evil/hook", "late"); !denies(err, CheckRemoteScope, "a hook that toy at 0.1 does not own", "evil") {
		t.Errorf("a listener on a hook that serves does not hold: %v", err)
	}
	for _, c := range []struct {
		definition string
		check      int
		want       string
	}{
		{"probe@0.1", 0, ""},
		{"stable@1.1", 0, ""},
		{"probe@0.2", CheckRemoteProto, "probe at 0.2"},
		{"toy@0.1", CheckRemoteScope, "toy at 0.1, which is not marked callback"},
		{"other@0.1", CheckRemoteScope, "uses lists no key of other at 0.1"},
	} {
		err := h.Callback(c.definition)
		if c.check == 0 && err != nil || c.check != 0 && !denies(err, c.check, c.want) {
			t.Errorf("a callback of %s: %v, want check %d with %q", c.definition, err, c.check, c.want)
		}
	}
}

// A definition marked both is a registry and a callback at once (ADR-048 decision 16): a plugin
// registers with it where registers lists its key, and calls it back where uses does, and neither
// entry stands for the other.
func TestHandshakeOfADefinitionOfBothMarks(t *testing.T) {
	d := newTestDist()
	d.definitions = strings.Replace(handshakeServes, "{toy:", `{twice: [{version: "0.1", suite: 1, remote: both, classes: {twice: {provider: bound, consumer: open}}}],
  toy:`, 1)
	dist, err := ReadDistribution("distribution.yaml", d.text())
	if err != nil {
		t.Fatal(err)
	}
	const key = "[{key: twice, major: 0}]"
	for _, c := range []struct {
		fields                []string
		contributes, callback bool
	}{
		{[]string{"registers: " + key}, true, false},
		{[]string{"uses: [{key: twice, major: 0, as: need}]"}, false, true},
		{[]string{"registers: " + key, "uses: [{key: twice, major: 0, as: need}]"}, true, true},
	} {
		h, err := NewHandshake(dist, []byte(remoteText("acme/echo", append(c.fields, `requires: {remoteProtocol: [0], definitions: {twice: ["0.1"]}}`)...)))
		if err != nil {
			t.Fatal(err)
		}
		if err := h.Register("twice@0.1", "", ""); (err == nil) != c.contributes || err != nil && !denies(err, CheckRemoteScope, "registers lists no key of twice") {
			t.Errorf("%v: a registration = %v, want it admitted: %v", c.fields, err, c.contributes)
		}
		if err := h.Callback("twice@0.1"); (err == nil) != c.callback || err != nil && !denies(err, CheckRemoteScope, "uses lists no key of twice") {
			t.Errorf("%v: a callback = %v, want it admitted: %v", c.fields, err, c.callback)
		}
	}
}

// A listener is judged at the served major of the version that it names, which holds a
// version that requires.definitions of the kept manifest names, by the minor rule of
// check 2, as the contribution-set clause reads the mark of a hook at those majors: a
// listener of a served version that the manifest does not require is denied by check 9,
// as a contribution or a callback of a major that registers or uses does not list is
// (ADR-048 decision 39, decided under the owner's delegation of 2026-12-05).
func TestHandshakeJudgesAListenerAtARequiredVersion(t *testing.T) {
	d := newTestDist()
	d.definitions = strings.Replace(twoMajors, `remote: "no"`, `remote: "yes"`, 1)
	dist, err := ReadDistribution("distribution.yaml", d.text())
	if err != nil {
		t.Fatal(err)
	}
	h, err := NewHandshake(dist, []byte(remoteText("acme/echo", "hooks: [{hook: toy/told, stage: late}]", `requires: {remoteProtocol: [0], definitions: {toy: ["1.0"]}}`)))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Register("toy@1.0", "toy/told", "late"); err != nil {
		t.Errorf("a listener of the required version: %v", err)
	}
	if err := h.Register("toy@0.1", "toy/told", "late"); !denies(err, CheckRemoteScope, "toy at 0.1") {
		t.Errorf("a listener of a version that the manifest does not require: %v, want check 9", err)
	}
}

// A served major whose definition.yaml carries compatibleFrom admits at major 0 a minor
// from compatibleFrom up to the served one, at the handshake as at check 2: the gate, the
// attestation and a remote registration need the exact minor unless definition.yaml
// carries compatibleFrom (07-c4-plugin-sdk.md:552, the minor rule of section 4.1, which
// 07-c4-plugin-sdk.md:1129 and ADR-041 decision 13 point to). A minor below it or above the
// served one is denied by check 3.
func TestHandshakeReadsCompatibleFrom(t *testing.T) {
	d := newTestDist()
	d.definitions = `{toy: [{version: "0.3", compatibleFrom: "0.2", suite: 1, remote: contrib, classes: {toy.store: {provider: open, consumer: open}}}],
  probe: [{version: "0.4", compatibleFrom: "0.2", suite: 0, remote: callback, classes: {probe: {provider: open, consumer: open}}}]}`
	dist, err := ReadDistribution("distribution.yaml", d.text())
	if err != nil {
		t.Fatal(err)
	}
	kept := remoteText("acme/echo", "registers: [{key: toy.store, major: 0}]", "uses: [{key: probe, major: 0, as: need}]",
		`requires: {remoteProtocol: [0], definitions: {probe: ["0.2"], toy: ["0.2"]}}`)
	h, err := NewHandshake(dist, []byte(kept))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Verdict([]uint32{0}, []uint32{0}, digestOf([]byte(kept)), []string{"probe@0.3", "toy@0.2"}); err != nil {
		t.Errorf("Identify.definitions of minors from compatibleFrom: %v", err)
	}
	for _, def := range []string{"toy@0.2", "toy@0.3"} {
		if err := h.Register(def, "", ""); err != nil {
			t.Errorf("a registration of %s: %v", def, err)
		}
	}
	for _, def := range []string{"probe@0.2", "probe@0.4"} {
		if err := h.Callback(def); err != nil {
			t.Errorf("a callback of %s: %v", def, err)
		}
	}
	for _, def := range []string{"toy@0.1", "toy@0.4"} {
		if err := h.Register(def, "", ""); !denies(err, CheckRemoteProto, "toy at "+strings.TrimPrefix(def, "toy@")) {
			t.Errorf("a registration of %s: %v, want check 3", def, err)
		}
	}
}

// The plugin id of Identify is checked on the grammar of the manifest reader (ADR-041
// decision 19; ADR-063 decision 57, its note of 2026-12-05), and the error holds nothing
// of the id. A kept plugin.yaml that does not read makes no entry, so nothing is
// admitted on it.
func TestHandshakeChecksThePluginID(t *testing.T) {
	h := newHandshake(t)
	if err := h.ValidID("acme/echo"); err != nil {
		t.Errorf("acme/echo: %v", err)
	}
	for _, id := range []string{"", "acme", "Acme/echo", "acme/echo/x", "acme/-echo", "acme/ec ho"} {
		if err := h.ValidID(id); err == nil || id != "" && strings.Contains(err.Error(), id) {
			t.Errorf("%q: %v", id, err)
		}
	}
	if _, err := NewHandshake(Distribution{}, []byte("id: [")); err == nil {
		t.Error("a kept plugin.yaml that does not read made an entry")
	}
}
