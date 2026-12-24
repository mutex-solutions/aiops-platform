// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The rules of a request that every provider keeps alike, so the row and the fake
// state each once (ADR-061 decisions 17 and 18). Each returns an error that matches
// ErrUsage or ErrRefused, or nil.

var (
	kebab = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	hook  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`) // a key or a hook, as boot reads signed
	// byDigest is an OCI reference by digest, as dist.yaml names its release (08:401).
	byDigest = regexp.MustCompile(`^(oci://)?[^@\s]+@sha256:[0-9a-f]{64}$`)
)

func usage(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrUsage, fmt.Sprintf(format, a...))
}

func refused(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrRefused, fmt.Sprintf(format, a...))
}

// ProfileName refuses a profile that is not a name.
func ProfileName(p string) error {
	if p == "" || p == "." || p == ".." || strings.ContainsAny(p, `/\`) {
		return usage("%q is not the name of a profile", p)
	}
	return nil
}

// TrustForm refuses a trust add that ADR-020 decisions 5 to 7 do not allow: both forms
// or neither, an id pattern that is neither <owner>/<name> nor <owner>/* or whose owner
// is aiops or contrib, which only the release table admits, a runtime other than inproc
// and remote, and a signed entry that names no key or hook.
func TrustForm(r TrustRequest) error {
	switch {
	case r.Distribution && len(r.IDs)+len(r.Runtimes)+len(r.Signed) > 0:
		return refused("a distribution root takes no ids, runtimes or signed entries (ADR-020 decision 5)")
	case !r.Distribution && len(r.IDs) == 0:
		return refused("trust add takes the id patterns of a signer, or a distribution root (ADR-020 decision 5)")
	}
	for _, p := range r.IDs {
		owner, name, ok := strings.Cut(p, "/")
		if !ok || !kebab.MatchString(owner) || name != "*" && !kebab.MatchString(name) || owner == "aiops" || owner == "contrib" {
			return refused("%q is not an id pattern: <owner>/<name> or <owner>/*, of an owner other than aiops and contrib (ADR-020 decision 6)", p)
		}
	}
	for _, rt := range r.Runtimes {
		switch rt {
		case "inproc", "remote":
		case "wasm":
			return refused("the runtime wasm is refused, since gate check 1 denies it (ADR-020 decision 6)")
		default:
			return refused("%q is not a runtime: inproc or remote, and none for packs only (ADR-020 decision 6)", rt)
		}
	}
	for _, s := range r.Signed {
		if !hook.MatchString(s) {
			return refused("%q names no signed key or hook (ADR-020 decision 7)", s)
		}
	}
	return nil
}

// CannotDisable refuses a change that disables or removes the row id of the profile
// that rd renders, which the manager cannot make (ADR-061 decision 17; ADR-062 decision
// 12): a row of aiops-cli in the profile cli, the transport's rows reload-socket and
// reload, a required row, and the last enabled provider of a provider-bound or
// consumer-bound key, whose consumers would lose it. Each refusal says to edit the
// profile layer and restart the process.
func CannotDisable(rd launch.Rendered, profile, id string) error {
	i := slices.IndexFunc(rd.Composition.Rows, func(r launch.Row) bool { return r.ID == id })
	if i < 0 {
		return refused("%s composes no row %q", profile, id)
	}
	r := rd.Composition.Rows[i]
	why := ""
	switch {
	case profile == "cli" && (r.Plugin == "aiops/cli" || r.Plugin == "aiops/operations" || strings.HasPrefix(r.Plugin, "aiops/command-")):
		why = "it is a row of aiops-cli, which runs this command"
	case r.Plugin == "aiops/reload-socket" || r.Plugin == "aiops/reload":
		why = "it carries the submission of this command (ADR-062 decision 12)"
	case r.Required || slices.Contains(rd.Required.Rows, id):
		why = "it is a required row"
	}
	for _, k := range rd.Keys {
		if why == "" && slices.Equal(k.Rows, []string{id}) && (k.Provider == "bound" || k.Consumer == "bound") {
			why = "it is the last enabled provider of the bound key " + k.Name
		}
	}
	if why != "" {
		return refused("the manager cannot disable or remove %s of %s: %s; edit profiles/%s/aiops.patch.yml and restart the process", id, profile, why, profile)
	}
	return nil
}

// CannotRemove refuses the removal of the installed artifact id from the profile that
// rd renders, which takes away the rows whose origin is id, when one of them is a row
// that CannotDisable refuses, or when they are every enabled provider of a bound or a
// required key (ADR-061 decision 17).
func CannotRemove(rd launch.Rendered, profile, id string) error {
	lost := map[string]bool{}
	for _, row := range rd.Composition.Rows {
		if row.Origin != id {
			continue
		}
		if err := CannotDisable(rd, profile, row.ID); err != nil {
			return err
		}
		lost[row.ID] = true
	}
	for _, k := range rd.Keys {
		bound := k.Provider == "bound" || k.Consumer == "bound" || slices.Contains(rd.Required.Keys, k.Name)
		if bound && len(k.Rows) > 0 && !slices.ContainsFunc(k.Rows, func(row string) bool { return !lost[row] }) {
			return refused("the manager cannot remove %s from %s: its rows are the last enabled providers of the key %s; edit profiles/%s/profile.yaml and restart the process",
				id, profile, k.Name, profile)
		}
	}
	return nil
}

// Shows reports whether a final result passed and shows the change of command on
// target (ADR-062 decision 11): its report holds the row of enable as ACTIVE, and holds
// neither the row of disable nor a row of the group of the artifact that remove
// removed; a pass of install shows its change.
func Shows(r *reload.WireResult, command, target string) bool {
	if r == nil || r.Status != reload.Passed {
		return false
	}
	for _, row := range r.Report.Rows {
		switch {
		case command == reload.CommandEnable && row.ID == target:
			return row.State == string(kernel.Active)
		case command == reload.CommandDisable && row.ID == target,
			command == reload.CommandRemove && strings.HasPrefix(row.ID, Group(target)+":"):
			return false
		}
	}
	return command != reload.CommandEnable
}

// PurgeForm refuses a purge with no confirmation, naming what it would drop, and one whose
// scope no process reads (added at 0.7; ADR-042 decision 8; ADR-062 decision 29).
func PurgeForm(r PurgeRequest) error {
	if r.Scope == "" || len(r.Scope) > reload.MaxScope {
		return usage("plugin purge takes the id of a plugin or of an installed artifact, of at most %d bytes", reload.MaxScope)
	}
	if !r.Confirm {
		return usage("plugin purge drops the durable data of %s, which cannot be recovered: confirm it with --confirm", r.Scope)
	}
	return nil
}

// PurgeAnswer is what the answer of the process to the purge of scope comes to (added at
// 0.7; ADR-061 decision 86): what was dropped; ErrRefused where a cause says that nothing
// was; and ErrNotPurged for any other error, which may follow a purge of a part, and for a
// line of another form. A scope with nothing on record is refused, as a mistyped id is one;
// the process asked each store for it all the same (ADR-042 decision 4).
func PurgeAnswer(scope string, r reload.Reply) (Purged, error) {
	switch e := r.Error; {
	case r.V != reload.WireVersion:
		return Purged{}, NotPurged(scope, VerdictUnknown+": the process answered in another version")
	case e != nil:
		for _, c := range []string{reload.CauseInUse, reload.CauseNoReconciler, reload.CauseUnavailable,
			reload.CausePeer, reload.CauseBusy, reload.CauseRequest, reload.CauseVersion} {
			if e.Has(c) {
				return Purged{}, refused("nothing was purged of %s: %s", scope, e.Text)
			}
		}
		return Purged{}, NotPurged(scope, e.Text)
	case r.Purged == nil || r.Purged.Scope != scope:
		return Purged{}, NotPurged(scope, VerdictUnknown+": the process answered in another form")
	case len(r.Purged.Namespaces) == 0:
		return Purged{}, refused("nothing is recorded for %s: no plugin or artifact of that id declared durable data, or it is purged already; what a store still held under that id without a record is deleted", scope)
	}
	return Purged{Scope: scope, Namespaces: r.Purged.Namespaces}, nil
}

// NotPurged is the error of a purge of scope with no confirmed end (added at 0.7).
func NotPurged(scope, why string) error {
	return fmt.Errorf("%w: %s: %s; run the purge again, which finishes one that ended early", ErrNotPurged, scope, why)
}

// Group is the group under which the rows of the artifact id mount: its name
// (08:395, "a row id is <pack name>:<row>").
func Group(id string) string {
	_, name, _ := strings.Cut(id, "/")
	return name
}

// SmokeForm refuses a request of plugin smoke whose plugin directory or module cache
// is not an absolute path, or that names no release artifact by digest (added at 0.4).
func SmokeForm(r BuildRequest) error {
	if !strings.HasPrefix(r.Plugin, "/") || !strings.HasPrefix(r.ModCache, "/") || !byDigest.MatchString(r.Against) {
		return usage("plugin smoke takes the plugin directory %q and the module cache %q, each an absolute path, and the release artifact of --against by digest, not %q (08:401)",
			r.Plugin, r.ModCache, r.Against)
	}
	return nil
}

// Smoked refuses the rows of the test-only profile that plugin smoke booted unless
// each row is ACTIVE or names the keys it waits for (ADR-060 decision 58, reading 1;
// added at 0.4).
func Smoked(rows []launch.RowWait) error {
	var bad []string
	for _, r := range rows {
		if r.State != kernel.Active && len(r.WaitsFor) == 0 {
			bad = append(bad, fmt.Sprintf("%s is %q and waits for no key", r.ID, r.State))
		}
	}
	if len(rows) == 0 {
		bad = append(bad, "the test-only profile booted no row")
	}
	if len(bad) > 0 {
		return refused("plugin smoke: %s; every row is ACTIVE or says what it waits for (ADR-060 decision 58, reading 1)", strings.Join(bad, "; "))
	}
	return nil
}
