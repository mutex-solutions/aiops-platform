// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/submit"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// The profile commands (ADR-061 decisions 16, 20, 27 and 41): profile render and profile
// verify hand their request to the launcher's toolbox, which composes and admits with
// boot's code and this binary's module table, and write nothing, and render asks the
// process that runs the profile about each durable swap; profile init and
// profile sanitize write the home through Home.Write, under its lock and its snapshot.

// Render is profile render: the request as the launcher's toolbox renders it, with what
// drainedWait bounds the whole request drained: the connection has 5 s, and the manager gives the
// providers 5 s together, so a process that answers does so within it.
const drainedWait = 10 * time.Second

// durableSwaps says of it. With no home the toolbox composes the shipped profiles alone
// (ADR-061 decision 25), which no process runs.
func (l Library) Render(ctx context.Context, r def.RenderRequest) (launch.Rendered, error) {
	r.RenderRequest.Trust = cmp.Or(r.Caller.Trust, r.RenderRequest.Trust)
	rd, err := l.compose(ctx, r)
	stopped := slices.ContainsFunc(rd.Diagnostics, func(d launch.Diagnostic) bool { return !d.Warning && d.Check == "compose" })
	if err != nil || r.Home == "" || stopped { // a composition that stopped holds no row
		return rd, err
	}
	ds, err := l.durableSwaps(ctx, r.RenderRequest, r.AcceptLoss, rd)
	if err != nil {
		return launch.Rendered{}, err
	}
	rd.Diagnostics = append(rd.Diagnostics, ds...)
	return rd, nil
}

// compose is the render of the toolbox for a request that is well formed.
func (l Library) compose(ctx context.Context, r def.RenderRequest) (launch.Rendered, error) {
	if r.Home != "" {
		if _, err := l.home(r.Home, r.RenderRequest.Trust); err != nil {
			return launch.Rendered{}, err
		}
	}
	if err := def.ProfileName(r.Profile); err != nil {
		return launch.Rendered{}, err
	}
	return l.Box.Render(ctx, r.RenderRequest)
}

// durableSwaps names each durable swap of the candidate rd of q with its precondition,
// Drained() of the provider that goes (ADR-064 decision 30; ADR-062 decision 28). A
// process that runs the profile on the home is asked what provides each durable-class key
// and what that says: a true answer is a warning, and any other an error, but for a definition
// of lost, whose rows the caller accepts to lose. With no process, a swap away from a plugin
// that the last one left as the keeper of the data is an error, since boot refuses it. Where no
// answer comes otherwise, the swap is not evaluated: a warning with the reason.
func (l Library) durableSwaps(ctx context.Context, q launch.RenderRequest, lost []string, rd launch.Rendered) ([]launch.Diagnostic, error) {
	st, runs := submit.ProcessOf(q.Home, q.Profile)
	if !runs {
		had, err := storesOf(q.Home, q.Profile)
		if err != nil {
			return nil, err
		}
		ds, err := l.unevaluatedSwaps(ctx, q, rd, "no running process", had)
		for _, text := range strandedBy(had, rd) {
			ds = append(ds, launch.Diagnostic{Check: "drained", Text: text})
		}
		return ds, err
	}
	as, why, err := askDrained(ctx, q.Home, q.Profile)
	if err != nil {
		return nil, err
	}
	if why != "" {
		return l.unevaluatedSwaps(ctx, q, rd, why, nil)
	}
	// The process answers for the rows of its role, so the candidate is that of its role.
	var roles []string
	if st.Role != "" && st.Role != launch.RoleAll {
		roles = []string{st.Role}
	}
	if !slices.Equal(q.Roles, roles) {
		q.Roles, q.Dumps = roles, nil
		if rd, err = l.Box.Render(ctx, q); err != nil {
			return nil, err
		}
	}
	now := map[string][]provider{}
	for _, a := range as {
		now[a.Key] = append(now[a.Key], provider{a.Row, a.Plugin})
	}
	var out []launch.Diagnostic
	for _, a := range as {
		next, gone := providersOf(rd, a.Key), provider{a.Row, a.Plugin}
		if slices.Contains(next, gone) {
			continue
		}
		said := "Drained() is false in the running process; stop what writes to it and let it drain"
		switch {
		case a.Drained:
			said = "Drained() is true in the running process"
		case !a.Registered:
			said = "Drained() counts as false, as the provider registered no Drained() with the running process"
		case a.Error != "":
			said = "Drained() failed in the running process: " + a.Error
		}
		accepted := !a.Drained && slices.Contains(lost, cmp.Or(a.Definition, a.Key))
		if accepted {
			said += "; what it holds is lost, as --accept-loss says"
		}
		out = append(out, durableSwap(a.Key, gone, now[a.Key], next, said, a.Drained || accepted))
	}
	return out, nil
}

// askDrained asks the plugin manager of the process on home, once and with no wait for a connection,
// what the providers of its durable-class keys say. why says why there is no answer. A render writes
// nothing, so it makes no key pair of the site operator where the home has none yet.
func askDrained(ctx context.Context, home, profile string) (as []wire.Drained, why string, err error) {
	h := Home{Dir: home}
	key, err := h.readSiteKey()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "the home has no key pair of the site operator yet, which the first plugin install, enable, disable or remove makes", ctx.Err()
	} else if err = cmp.Or(h.owned(), err); err != nil {
		return nil, "the running process was not asked: " + err.Error(), ctx.Err()
	}
	return submit.Drained(ctx, submit.Ask{Home: home, Profile: profile, Key: key, Wait: drainedWait})
}

// unevaluatedSwaps names the durable swaps that the patches, the bundles or the
// distribution of q bring to what the home composes without them. Which providers ran
// before had says of its keys, and no file of the home of any other durable-class key of the
// candidate, for which one line says that a swap would not show.
func (l Library) unevaluatedSwaps(ctx context.Context, q launch.RenderRequest, rd launch.Rendered, why string, had map[string][]string) ([]launch.Diagnostic, error) {
	base := rd
	if len(q.Patches) > 0 || q.Bundles != "" || q.Against != "" {
		q.Patches, q.Bundles, q.Against, q.Dumps = nil, "", "", nil
		var err error
		base, err = l.Box.Render(ctx, q)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil { // without them the home does not render, so there is nothing to compare
			base = launch.Rendered{}
		}
	}
	why = "Drained() is not evaluated: " + why
	var out []launch.Diagnostic
	named := map[string]bool{}
	for key := range had {
		named[key] = true
	}
	for _, k := range base.Keys {
		if !k.Durable || had[k.Name] != nil {
			continue
		}
		now, next := providersOf(base, k.Name), providersOf(rd, k.Name)
		for _, gone := range now {
			if !slices.Contains(next, gone) {
				out, named[k.Name] = append(out, durableSwap(k.Name, gone, now, next, why, true)), true
			}
		}
	}
	var rest []string
	for _, k := range rd.Keys {
		if k.Durable && !named[k.Name] {
			rest = append(rest, k.Name)
		}
	}
	if len(rest) > 0 {
		out = append(out, launch.Diagnostic{Check: "drained", Warning: true,
			Text: fmt.Sprintf("a durable swap of %s would not show here; %s", strings.Join(rest, ", "), why)})
	}
	return out, nil
}

// storesOf reads the record that the last process of the profile left on the home: the plugins
// that keep the data of each durable-class key, nil where there is none.
func storesOf(home, profile string) (map[string][]string, error) {
	var all map[string]map[string][]string
	b, err := os.ReadFile(filepath.Join(home, reload.RunDir, reload.StoresFile))
	if err == nil {
		err = json.Unmarshal(b, &all)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("the record of the plugins that keep the data of %s: %w", profile, err)
	}
	return all[profile], nil
}

// strandedBy names each durable-class key that rd gives a provider without one that had says
// keeps its data. No process runs, so nobody can ask its Drained(), and boot refuses to start
// (ADR-064 decision 30).
func strandedBy(had map[string][]string, rd launch.Rendered) (out []string) {
	for _, key := range slices.Sorted(maps.Keys(had)) {
		var next []string
		for _, p := range providersOf(rd, key) {
			next = append(next, p.plugin)
		}
		for _, id := range had[key] {
			if len(next) != 0 && !slices.Contains(next, id) {
				out = append(out, fmt.Sprintf("durable swap of %s: %s -> %s: Drained() of %q is not evaluated, since %s keeps its data and no process runs; the site would not start: "+
					"start it with %s and swap the provider in the running process", key, id, strings.Join(next, ", "), key, id, id))
			}
		}
	}
	return out
}

// stranded refuses what a stopped site would not start with (strandedBy).
func stranded(h Home, profile string, rd launch.Rendered) error {
	if submit.Running(h.Dir, profile) {
		return nil
	}
	had, err := storesOf(h.Dir, profile)
	if texts := strandedBy(had, rd); err == nil && len(texts) != 0 {
		err = refused("%s", strings.Join(texts, "; "))
	}
	return err
}

// provider is a row that provides a key and its plugin: a row that runs another plugin is
// another provider.
type provider struct{ row, plugin string }

// providersOf lists the enabled rows of rd that provide key.
func providersOf(rd launch.Rendered, key string) []provider {
	i := slices.IndexFunc(rd.Keys, func(k launch.KeyProviders) bool { return k.Name == key })
	if i < 0 {
		return nil
	}
	var out []provider
	for _, r := range rd.Composition.Rows {
		if slices.Contains(rd.Keys[i].Rows, r.ID) {
			out = append(out, provider{r.ID, r.Plugin})
		}
	}
	return out
}

// durableSwap is the line of one swap of key: gone leaves, and what next holds and now
// does not takes over.
func durableSwap(key string, gone provider, now, next []provider, said string, warning bool) launch.Diagnostic {
	to := "no row"
	var in []string
	for _, p := range next {
		if !slices.Contains(now, p) {
			in = append(in, p.row+" ("+p.plugin+")")
		}
	}
	if len(in) > 0 {
		to = strings.Join(in, ", ")
	}
	return launch.Diagnostic{Check: "drained", Warning: warning,
		Text: fmt.Sprintf("durable swap of %s: %s (%s) -> %s; %s", key, gone.row, gone.plugin, to, said)}
}

// VerifyProfile is profile verify: the render of the profile, cli when none is named,
// for its departures from the release bindings, with no dump
// (08-profiles-roadmap-adrs.md:366).
func (l Library) VerifyProfile(ctx context.Context, r def.RenderRequest) (launch.Rendered, error) {
	r.Profile, r.Dumps = cmp.Or(r.Profile, "cli"), nil
	r.RenderRequest.Trust = cmp.Or(r.Caller.Trust, r.RenderRequest.Trust)
	return l.compose(ctx, r)
}

// InitProfile is profile init: it copies the shipped profiles/<p>/profile.yaml into the
// home, unless the home holds one, which it keeps (ADR-060 decision 27).
func (l Library) InitProfile(ctx context.Context, r def.ProfileRequest) (def.Change, error) {
	h, err := l.home(r.Home, r.Trust)
	if err != nil {
		return def.Change{}, err
	}
	if err := def.ProfileName(r.Profile); err != nil {
		return def.Change{}, err
	}
	shipped, err := l.Box.Shipped(ctx)
	if err != nil {
		return def.Change{}, err
	}
	rel := "profiles/" + r.Profile + "/profile.yaml"
	data, ok := shipped[rel]
	if !ok {
		return def.Change{}, refused("no shipped profile %s", r.Profile)
	}
	var ch def.Change
	note := "copied the shipped profile " + r.Profile + " to " + rel
	done, err := h.Write(ctx, Write{
		Command: "profile init " + r.Profile,
		Plan: func() ([]Change, error) {
			switch _, err := os.Lstat(h.path(rel)); {
			case err == nil:
				note = "the home holds " + rel + ", which is kept"
				return nil, nil
			case !errors.Is(err, fs.ErrNotExist):
				return nil, err
			}
			return []Change{{Path: rel, Data: data}}, nil
		},
		Submit: func(context.Context) error { ch.Outcome, ch.Reason = submission(h, r.Profile); return nil },
	})
	ch.Written, ch.Notes = done.Written, done.Notes
	if err == nil {
		ch.Notes = append(ch.Notes, note)
	}
	return ch, err
}

// SanitizeProfile is profile sanitize: under the lock it renders the profile, cli when
// none is named, and sets aside the layer file of the home that stops its composition,
// its profile layer or the site layer, then renders again with that file read as
// absent, as dsh's sanitizeProfile does (ADR-061 decision 41; dsh §3.4); and its
// plugins.lock where it does not read, whose rows boot detaches. Each file set aside is
// copied to <name>.bak-<time> and removed, and the profile is submitted.
func (l Library) SanitizeProfile(ctx context.Context, r def.ProfileRequest) (def.Change, error) {
	h, err := l.home(r.Home, r.Trust)
	if err != nil {
		return def.Change{}, err
	}
	p := cmp.Or(r.Profile, "cli")
	if err := def.ProfileName(p); err != nil {
		return def.Change{}, err
	}
	layers := []string{"profiles/" + p + "/aiops.patch.yml", "aiops.patch.yml"}
	stamp := time.Now().UTC().Format("20060102T150405Z")
	var ch def.Change
	var notes []string
	var stops string // what still stops the profile once the layers are set aside
	done, err := h.Write(ctx, Write{
		Command: "profile sanitize " + p,
		Plan: func() ([]Change, error) {
			var aside []string
			if _, err := readLock(h, p); err != nil {
				aside = append(aside, "profiles/"+p+"/plugins.lock")
				notes = append(notes, fmt.Sprintf("%v: set aside as plugins.lock.bak-%s", err, stamp))
			}
			for { // each turn sets aside one more layer, so it ends
				rd, err := l.Box.Render(ctx, launch.RenderRequest{Home: h.Dir, Profile: p, Trust: h.trustFile, Server: p != "cli", Aside: aside})
				if err != nil {
					return nil, err
				}
				i := slices.IndexFunc(rd.Diagnostics, func(d launch.Diagnostic) bool {
					return !d.Warning && d.Check == "compose" && slices.Contains(layers, d.File) && !slices.Contains(aside, d.File)
				})
				if i < 0 {
					stops = texts(rd.Diagnostics)
					break
				}
				d := rd.Diagnostics[i]
				aside = append(aside, d.File)
				notes = append(notes, fmt.Sprintf("%s: set aside as %s.bak-%s", d.Text, path.Base(d.File), stamp))
			}
			var changes []Change
			for _, f := range aside {
				data, err := os.ReadFile(h.path(f))
				if err != nil {
					return nil, err
				}
				changes = append(changes, Change{Path: f + ".bak-" + stamp, Data: data}, Change{Path: f, Remove: true})
			}
			if len(changes) == 0 && stops == "" {
				notes = append(notes, "no layer file of the home stops the composition of "+p)
			}
			return changes, nil
		},
		Submit: func(context.Context) error { ch.Outcome, ch.Reason = submission(h, p); return nil },
	})
	ch.Written, ch.Notes = done.Written, done.Notes
	if err == nil {
		ch.Notes = append(ch.Notes, notes...)
	}
	if err == nil && stops != "" {
		err = refused("%s still does not compose: %s; correct or move aside the file it names, a profile.yaml or a bundle, which sanitize does not set aside, or write a missing profile with profile init (ADR-061 decision 41)", p, stops)
	}
	return ch, err
}
