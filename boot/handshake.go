// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Handshake is the handshake entry of the gate on one remote row (ADR-063 decisions 15,
// 16 and 57; ADR-041 decision 7): every clause of checks 3 and 9 on what a connection to
// the row's instance brings, against the served data of the signed distribution manifest
// and the plugin.yaml that install kept for the row, at the digest that the generation
// pins. The proxy reaches it through the key remoteHandshake of launch, whose value
// offers the verdict and the check of Identify.plugin, and the check binary links it
// (ADR-044 decision 42). boot does not import the kernel side of the protocol, so the
// entry takes types of the standard library. Each denial is a *HandshakeDenial that
// names its check, and its reason holds nothing that the peer sent but numbers and the
// names that the entry found in its own data (ADR-061 decisions 52 and 61).
type Handshake struct {
	man    Manifest
	digest string // of the kept plugin.yaml
	serves Serves
}

// HandshakeDenial is a denial of the handshake entry: the check that denies, 3 or 9, and
// the reason. The proxy refuses with gate-check-3 or gate-check-9 by GateCheck, which a
// caller with no import of boot reads through an interface.
type HandshakeDenial struct {
	Check  int
	Reason string
}

func (d *HandshakeDenial) Error() string { return fmt.Sprintf("gate check %d: %s", d.Check, d.Reason) }

// GateCheck returns the check that denies.
func (d *HandshakeDenial) GateCheck() int { return d.Check }

func deny(check int, format string, a ...any) error {
	return &HandshakeDenial{Check: check, Reason: fmt.Sprintf(format, a...)}
}

// NewHandshake returns the handshake entry of the row whose plugin.yaml install kept,
// kept, against the served data of d. A kept file that does not read makes no entry:
// check 1 denies its row at admission (ADR-048 decision 24).
func NewHandshake(d Distribution, kept []byte) (*Handshake, error) {
	m, err := ReadManifest("the kept plugin.yaml", kept, ManifestLenient)
	if err != nil {
		return nil, err
	}
	return &Handshake{man: m, digest: digestOf(kept), serves: d.Serves}, nil
}

// ValidID checks Identify.plugin on the grammar of the manifest reader (ADR-041 decision
// 19; ADR-063 decision 57, its note of 2026-12-05). The error holds the length of the id
// and nothing of its text.
func (*Handshake) ValidID(id string) error {
	if !okManifestID(id) {
		return fmt.Errorf("Identify.plugin, %d bytes, is no plugin id <owner>/<name> of kebab-case segments (ADR-041 decision 19)", len(id))
	}
	return nil
}

// Verdict judges the two Hello lists and Identify (ADR-041 decisions 7 and 11): the
// kernel's majors and the plugin's share one, the manifest digest is that of the kept
// plugin.yaml, and serves holds each definition version that Identify names.
func (h *Handshake) Verdict(kernel, plugin []uint32, digest string, definitions []string) error {
	if !slices.ContainsFunc(plugin, func(m uint32) bool { return slices.Contains(kernel, m) }) {
		return deny(CheckRemoteProto, "the plugin speaks the majors %v and the kernel %v: no major is common (07-c4-plugin-sdk.md:1128)", plugin, kernel)
	}
	if digest != h.digest {
		return deny(CheckRemoteProto, "Identify.manifest_digest is not %s, the digest of the plugin.yaml that install kept (ADR-063 decision 58)", h.digest)
	}
	for i, def := range definitions {
		if _, _, err := h.served(def); err != nil {
			return deny(CheckRemoteProto, "entry %d of Identify.definitions %v", i+1, err)
		}
	}
	return nil
}

// Register judges a Register of definition, a contribution when hook is empty and else
// a listener on hook at stage (ADR-041 decisions 13 and 14): its version is served, the
// served major of a contribution is marked contrib and registers lists a key of it, and a
// listener is on a hook that the served major owns marked remote, of a served major that
// holds a version that requires.definitions names, as the contribution-set clause reads
// the mark of a hook at those majors (ADR-048 decision 39, decided under the owner's
// delegation of 2026-12-05), and that hooks declares at stage.
func (h *Handshake) Register(definition, hook, stage string) error {
	sd, what, err := h.served(definition)
	if err != nil {
		return deny(CheckRemoteProto, "the registration %v", err)
	}
	if hook == "" {
		switch {
		case !sd.Contrib():
			return deny(CheckRemoteScope, "the registration names %s, which is not marked contrib (ADR-048 decision 39)", what)
		case !slices.ContainsFunc(h.man.Registers, func(k ManifestKey) bool { return declares(sd, k.Key, k.Major) }):
			return deny(CheckRemoteScope, "registers lists no key of %s (ADR-048 decision 39)", what)
		}
		return nil
	}
	switch name, _, _ := strings.Cut(definition, "@"); {
	case !sd.Hooks[hook].remote():
		return deny(CheckRemoteScope, "the registration is a listener on a hook that %s does not own marked remote (ADR-041 decision 14)", what)
	case !requiredAt(h.man, name, sd):
		return deny(CheckRemoteScope, "the registration is a listener of %s, which requires.definitions of the kept manifest does not name (ADR-048 decision 39)", what)
	case !slices.Contains(h.man.Hooks, ManifestHook{Hook: hook, Stage: stage}):
		return deny(CheckRemoteScope, "the registration is a listener on %s, and the hooks of the kept manifest do not declare it at that stage (ADR-020 decision 35)", hook)
	}
	return nil
}

// Callback judges a Callback of definition (ADR-041 decision 13): its version is served,
// the served major is marked callback and uses lists a key of it.
func (h *Handshake) Callback(definition string) error {
	sd, what, err := h.served(definition)
	switch {
	case err != nil:
		return deny(CheckRemoteProto, "the callback %v", err)
	case !sd.Callback():
		return deny(CheckRemoteScope, "the callback names %s, which is not marked callback (ADR-048 decision 39)", what)
	case !slices.ContainsFunc(h.man.Uses, func(u ManifestUse) bool { return declares(sd, u.Key, u.Major) }):
		return deny(CheckRemoteScope, "uses lists no key of %s (ADR-048 decision 39)", what)
	}
	return nil
}

// served returns the served major that holds def, name@major.minor, by the minor rule of
// section 4.1 that 07-c4-plugin-sdk.md:1129 points to, as check 2 reads it: at major 0
// the exact minor, or one from the compatibleFrom of the served major up to the served
// minor (07-c4-plugin-sdk.md:552), and at a stable major a served minor at least the one
// named; and def as the entry names it from its own data: the name only where serves
// holds it, and the version as numbers. The error says why none does, in those words.
func (h *Handshake) served(def string) (ServedDefinition, string, error) {
	name, version, _ := strings.Cut(def, "@")
	major, minor, ok := majorMinor(version)
	if !ok {
		return ServedDefinition{}, "", errors.New("is no definition version name@major.minor")
	}
	sds, known := h.serves.Definitions[name]
	what := fmt.Sprintf("a definition at %d.%d", major, minor)
	if known {
		what = fmt.Sprintf("%s at %d.%d", name, major, minor)
	}
	for _, sd := range sds {
		if minorServed(version, sd.Version, sd.CompatibleFrom) {
			return sd, what, nil
		}
	}
	return ServedDefinition{}, what, fmt.Errorf("names %s, which the distribution does not serve (ADR-041 decision 13)", what)
}

// declares reports whether the served major sd declares key at major.
func declares(sd ServedDefinition, key string, major int) bool {
	_, ok := sd.Classes[key]
	m, _, _ := majorMinor(sd.Version)
	return ok && m == major
}
