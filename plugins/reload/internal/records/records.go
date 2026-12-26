// SPDX-License-Identifier: Apache-2.0

// Package records is what the reload row says on the audit chain of the platform of its
// generations and of who asked for them (ADR-065 decision 9; ADR-066 decision 17): ids, digests
// and what the platform itself says, and no text of a caller.
package records

import (
	"cmp"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/mutex-solutions/aiops-platform/plugins/reload/internal/engine"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// maxText is the bytes that one value of a record holds, or that its ids have together.
const maxText = 16 << 10

// Of is the record of v. signed and err are what the launcher says of its composition.
func Of(v engine.Verdict, signed launch.Signed, err error) audit.Record {
	if v.Refused {
		r := asked("composition.refused", v.Result)
		r.Detail["stage"], r.Detail["causes"] = string(v.Result.Stage), list(wire.EncodeError(v.Result.Err).Causes)
		if v.Result.Digest != (launch.Digest{}) {
			r.Detail["digest"] = digest(v.Result.Digest)
		}
		return r
	}
	r := asked("composition.applied", v.Result)
	r.Detail["digest"], r.Detail["verdict"] = digest(v.Composition.Digest), "fail"
	if v.Generation != 0 {
		r.Object = strconv.FormatUint(v.Generation, 10)
	}
	switch {
	case v.Applying:
		r.Action = "composition.applying"
		delete(r.Detail, "verdict")
	case v.Abandoned:
		r.Detail["verdict"] = "abandoned"
	case v.Report.Pass:
		r.Detail["verdict"] = "pass"
	}
	if v.Restores != 0 {
		r.Action = "composition.restored"
		r.Detail["restores"] = strconv.FormatUint(v.Restores, 10)
		r.Detail["kept"] = "durable writes and expand-only migrations of the failed generation"
	}
	var failed, signers []string
	for _, row := range v.Report.Rows {
		if row.Outcome == "fail" {
			failed = append(failed, row.ID)
		}
	}
	r.Detail["distribution"] = signed.Distribution
	if err != nil {
		r.Detail["distribution"], signers = "unknown", []string{"unknown"}
	}
	for _, id := range slices.Sorted(maps.Keys(signed.Signers)) {
		signers = append(signers, id+"="+cmp.Or(signed.Signers[id], "unknown"))
	}
	for name, ids := range map[string][]string{"failed": failed, "signers": signers} {
		if len(ids) > 0 {
			r.Detail[name] = list(ids)
		}
	}
	return r
}

// Losses is the record of what the operator of v accepts to lose, made before it is lost: each
// provider that the generation takes away, with what it said of its store.
func Losses(v engine.Verdict) audit.Record {
	r := asked("composition.loss_accepted", v.Result)
	r.Object = strconv.FormatUint(v.Generation, 10)
	r.Detail["digest"] = digest(v.Composition.Digest)
	var definitions, providers []string
	for _, a := range v.Result.Admission.Losses {
		said := "not drained"
		switch {
		case a.Drained:
			said = "drained"
		case !a.Registered || a.Err != "":
			said = "unknown"
		}
		definitions = append(definitions, a.Definition)
		providers = append(providers, fmt.Sprintf("%s=%s (%s)", a.Row, a.Plugin, said))
	}
	slices.Sort(definitions)
	r.Detail["definitions"], r.Detail["providers"] = list(slices.Compact(definitions)), list(providers)
	return r
}

// asked is a record that names who asked for the operation of res, by which command, and the
// rows that its plan changes, where a person did.
func asked(action string, res def.Result) audit.Record {
	r := audit.Record{Action: action, Detail: map[string]string{}}
	if res.Op.Actor == "" {
		return r
	}
	r.Actor, r.Detail["operation"] = text(res.Op.Actor), text(res.Op.Source)
	var rows []string
	for _, e := range res.Plan.Entries {
		if e.Action != launch.ActionUnchanged {
			rows = append(rows, e.ID)
		}
	}
	if len(rows) > 0 {
		r.Detail["rows"] = list(rows)
	}
	return r
}

func digest(d launch.Digest) string { return "sha256:" + hex.EncodeToString(d[:]) }

// list joins ids, and says how many it leaves out beyond maxText bytes.
func list(ids []string) string {
	var b strings.Builder
	for i, id := range ids {
		if b.Len()+len(id) > maxText {
			fmt.Fprintf(&b, " and %d more", len(ids)-i)
			break
		}
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(text(id))
	}
	return b.String()
}

// text is s with nothing in it that the chain refuses, cut at maxText bytes.
func text(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return unicode.ReplacementChar
		}
		return r
	}, strings.ToValidUTF8(s, "\uFFFD"))
	return strings.ToValidUTF8(s[:min(len(s), maxText)], "")
}
