// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	nethttp "net/http"
	"runtime/debug"
	"slices"
	"strings"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

type blockedNotice struct {
	Title, Row, Reason string
	Unfit, Cluster     bool // Unfit: its bundle does not compose
	Where, File        string
}

type blockers struct {
	List []blockedNotice
	More int
}

type addedSummary struct {
	Title, Path, Description, Version, Publisher string
	Bundle                                       bool
	State                                        mark
	Reason                                       string
}

type addedPluginsView struct {
	Note, Version string
	Blocked       blockers
	Added         []addedSummary
	Release       pluginsView
}

type addedRowView struct {
	ID, Reason, Health, SetBy, File string
	State                           mark
	Mounted                         bool
	Activations                     uint64
	Settings                        []string
}

type decidedView struct {
	Row, What, File string
	Git             bool
}

type switchedOff struct {
	Row, Where, File string
	Held             bool
}

type networkView struct {
	Address string
	Setting bool
}

type addedPluginView struct {
	ID, Title, Version, Publisher, License string
	Bundle, Cluster                        bool
	State                                  mark
	Blocked                                blockers
	Rows                                   []addedRowView
	Decided                                []decidedView
	SettingsInGit, SwitchInGit             bool
	Trusted, Unsigned                      bool // Unsigned: allowUnsigned names it
	Remote, Started, Missing               bool
	Off                                    []switchedOff
	Secrets, Key                           []string
	Pattern, Digest, Index                 string
	Description, Source                    string
	Support, Registers, RunsAs             []string
	Network                                []networkView
	NoNetwork                              string
}

// addedSite joins the two parts of Site by row, not by the plugin that a row runs.
type addedSite struct {
	added    map[string]operations.Added
	rows     map[string]bool
	mounted  map[string]plugininventory.Row
	blocked  map[string][]operations.Blocked
	blockers []operations.Blocked
}

func addedOf(site pluginmanager.Site) addedSite {
	s := addedSite{added: map[string]operations.Added{}, rows: map[string]bool{}, mounted: map[string]plugininventory.Row{},
		blocked: map[string][]operations.Blocked{}, blockers: site.Blocked}
	for _, x := range site.Added {
		s.added[x.ID] = x
		for _, r := range x.Rows {
			s.rows[r.ID] = true
		}
	}
	for _, x := range site.Mounted {
		s.mounted[x.ID] = x
	}
	for _, x := range site.Blocked {
		s.blocked[x.Added] = append(s.blocked[x.Added], x)
	}
	return s
}

func (s addedSite) notices(id string, cluster bool) blockers {
	list := s.blockers
	if id != "" && len(s.blocked[id]) > 0 {
		// Keep a blocker of this plugin in view even when the list is cut.
		list = slices.Clone(s.blocked[id])
		for _, b := range s.blockers {
			if b.Added != id {
				list = append(list, b)
			}
		}
	}
	p := blockers{More: max(0, len(list)-3)}
	for _, b := range list[:min(len(list), 3)] {
		x := s.added[b.Added]
		n := blockedNotice{Title: cmp.Or(x.Title, b.Added), Row: b.Row, Reason: b.Reason, Unfit: x.Why != "", Cluster: cluster}
		if i := slices.IndexFunc(x.Rows, func(r operations.AddedRow) bool { return r.ID == b.Row }); i >= 0 && x.Rows[i].EnabledBy.Above() {
			n.Where, n.File = layerPlace(x.Rows[i].EnabledBy)
		}
		p.List = append(p.List, n)
	}
	return p
}

func addedPath(id string, bundle bool) string {
	owner, name, artifact := strings.Cut(id, "/")
	if bundle && !artifact && operations.BundleName(owner) || !bundle && artifact && validArtifactPart(owner) && validArtifactPart(name) {
		return adminPluginsPath + "/" + id
	}
	return ""
}

func validArtifactPart(s string) bool { return len(s) <= 128 && operations.BundleName(s) }

const (
	offRow = iota
	wellRow
	lessRow
	notOnRow
	waitingRow
	failedRow
	heldRow
)

func (s addedSite) status(r operations.AddedRow, blocked *operations.Blocked) (state mark, reason string, rank int) {
	if blocked != nil {
		return mark{"Held back", "error"}, cmp.Or(blocked.Reason, r.Denied), heldRow
	}
	if !r.Enabled {
		return mark{"Switched off", ""}, r.Denied, offRow
	}
	if r.Denied != "" {
		return mark{"Held back", "error"}, r.Denied, heldRow
	}
	x, ok := s.mounted[r.ID]
	if !ok {
		return mark{"Not mounted", "warn"}, "", notOnRow
	}
	state, well := ran(x)
	switch {
	case well:
		return state, x.Reason, wellRow
	case state.Tone == "error":
		return state, x.Reason, failedRow
	case x.State == kernel.Active:
		return state, x.Reason, lessRow
	case x.State == kernel.Pending || len(x.WaitsFor) > 0 || x.Reason != "":
		return state, x.Reason, waitingRow
	}
	return state, x.Reason, notOnRow
}

func (s addedSite) summary(x operations.Added) (mark, string) {
	if x.Why != "" {
		return mark{"Does not fit", "error"}, x.Why
	}
	if bs := s.blocked[x.ID]; len(bs) > 0 {
		return mark{"Held back", "error"}, bs[0].Reason
	}
	worst, off := offRow, false
	state, reason := mark{"Switched off", ""}, ""
	for _, r := range x.Rows {
		m, why, rank := s.status(r, nil)
		off = off || rank == offRow
		if rank <= worst {
			continue
		}
		worst, state, reason = rank, m, why
		if rank == waitingRow {
			state = mark{"Waits for you", "warn"}
			if len(s.mounted[r.ID].WaitsFor) > 0 {
				reason = m.Word
			} else if reason == "" {
				reason = "The row gives no reason."
			}
		}
	}
	if worst == wellRow && off {
		return mark{"Partly on", "warn"}, ""
	}
	if worst == waitingRow && len(reason) > 200 {
		const ellipsis = "…"
		reason, _ = clip(reason, 200-len(ellipsis))
		reason += ellipsis
	}
	return state, reason
}

func releaseVersion(info *debug.BuildInfo) string {
	const module = "github.com/mutex-solutions/aiops-platform"
	if info == nil {
		return ""
	}
	for _, m := range append([]*debug.Module{&info.Main}, info.Deps...) {
		if m.Path == module && m.Version != "" && m.Version != "(devel)" {
			return strings.TrimPrefix(m.Version, "v")
		}
	}
	return ""
}

func (r *row) adminPlugins(w nethttp.ResponseWriter, q *nethttp.Request) {
	a := r.asks(q)
	site, code, note := a.adminSite()
	p := addedPluginsView{Note: note}
	if note == "" {
		s := addedOf(site)
		p.Blocked = s.notices("", r.cluster)
		for _, x := range site.Added {
			state, reason := s.summary(x)
			item := addedSummary{Title: cmp.Or(x.Title, x.ID), Path: addedPath(x.ID, x.Bundle), Bundle: x.Bundle, State: state, Reason: reason}
			if !x.Bundle {
				item.Description, item.Version, item.Publisher = x.Description, x.Version, x.Publisher
			}
			p.Added = append(p.Added, item)
		}
		p.Version = r.release
		p.Release = a.inventoryOf(func(x plugininventory.Row) bool { return s.rows[x.ID] || s.added[x.Origin].ID != "" })
	}
	r.render(w, code, "admin-plugins", "page", a.frame("Plugins", "Admin", p))
}

func (r *row) noAdminPlugin(w nethttp.ResponseWriter, q *nethttp.Request) {
	r.adminPluginMessage(w, r.asks(q), nethttp.StatusNotFound, noSuchPlugin)
}

const noSuchPlugin = "This site has no such plugin."

func (r *row) adminPluginMessage(w nethttp.ResponseWriter, a *asker, code int, note string) {
	r.render(w, code, "message", "page", a.frame("Plugins", "Admin", note))
}

func (r *row) adminPlugin(w nethttp.ResponseWriter, q *nethttp.Request) {
	owner, name := q.PathValue("owner"), q.PathValue("name")
	id, bundle := name, owner == ""
	if !bundle {
		id = owner + "/" + name
	}
	if addedPath(id, bundle) == "" {
		r.noAdminPlugin(w, q)
		return
	}
	a := r.asks(q)
	site, code, note := a.adminSite()
	if note != "" {
		r.adminPluginMessage(w, a, code, note)
		return
	}
	s := addedOf(site)
	x, ok := s.added[id]
	if !ok || x.Bundle != bundle {
		r.adminPluginMessage(w, a, nethttp.StatusNotFound, noSuchPlugin)
		return
	}
	p := s.detail(x, site.Trust, r.cluster)
	f := a.frame(p.Title, "Admin", p)
	f.Part = "Plugins"
	r.render(w, nethttp.StatusOK, "admin-plugin", "page", f)
}

func (s addedSite) detail(x operations.Added, trust operations.SiteTrust, cluster bool) addedPluginView {
	p := addedPluginView{ID: x.ID, Title: cmp.Or(x.Title, x.ID), Bundle: x.Bundle, Cluster: cluster}
	p.State, _ = s.summary(x)
	bs := s.blocked[x.ID]
	p.Blocked = s.notices(x.ID, cluster)
	for _, r := range x.Rows {
		var blocked *operations.Blocked
		if i := slices.IndexFunc(bs, func(b operations.Blocked) bool { return b.Row == r.ID }); i >= 0 {
			blocked = &bs[i]
		}
		state, reason, _ := s.status(r, blocked)
		m, mounted := s.mounted[r.ID]
		where, file := layerPlace(r.ConfigBy)
		p.Rows = append(p.Rows, addedRowView{r.ID, reason, string(m.Health), where, file, state, mounted, m.Activations, slices.Clone(r.Settings)})
		switchWhere, switchFile := layerPlace(r.EnabledBy)
		if !r.Enabled {
			off := switchedOff{Row: r.ID, Held: r.Denied != "" || blocked != nil}
			if r.EnabledBy.Above() {
				off.Where, off.File = switchWhere, switchFile
			}
			p.Off = append(p.Off, off)
		}
		p.Secrets = append(p.Secrets, r.Secrets...)
		if r.ConfigBy.Above() {
			git := r.ConfigBy.Layer == operations.LayerPatch
			p.SettingsInGit = p.SettingsInGit || git
			p.Decided = append(p.Decided, decidedView{r.ID, "Settings", file, git})
		}
		if r.EnabledBy.Above() {
			git := r.EnabledBy.Layer == operations.LayerPatch
			p.SwitchInGit = p.SwitchInGit || git
			p.Decided = append(p.Decided, decidedView{r.ID, "On or off", switchFile, git})
		}
	}
	slices.Sort(p.Secrets)
	p.Secrets = slices.Compact(p.Secrets)
	p.Trusted = x.Bundle
	if !x.Bundle {
		p.manifest(x, trust)
	}
	p.Missing = !p.Trusted || p.Remote && !p.Started || len(p.Off) > 0
	return p
}

func layerPlace(l operations.SiteLayer) (where, file string) {
	switch l.Layer {
	case operations.LayerBundle:
		return "with the plugin", ""
	case operations.LayerProfile:
		return "on this site", ""
	case operations.LayerSite:
		return "in aiops.patch.yml of the home", ""
	case operations.LayerPatch:
		return "in Git", l.File
	}
	return "", ""
}

//kernelcheck:allow-var a table, which nothing writes
var registryWords = map[string]string{
	"tools": "Functions for investigations", "connectors/tools": "Functions from connectors", "signals": "Sources of alerts",
	"notifiers": "Ways to send notices", "oncallProviders": "Sources of who is on call", "llmProviders": "Language services",
	"chatSurfaces": "Places to use chat", "identities": "Ways to identify people", "executors": "Ways to carry out changes",
	"commands": "Commands", "dashboards": "Dashboards",
}

func (p *addedPluginView) manifest(x operations.Added, trust operations.SiteTrust) {
	p.Version, p.Publisher, p.License = x.Version, x.Publisher, x.License
	p.Digest, p.Index = x.Digest, x.Index
	p.Description, p.Source, p.Support = x.Description, x.Source, slices.Clone(x.Support)
	if x.Signer == "unsigned" {
		p.Unsigned = slices.Contains(trust.AllowUnsigned, x.ID)
		p.Trusted = p.Unsigned
	} else if x.Signer != "" {
		p.Key = keyGroups(x.Signer)
		owner, _, _ := strings.Cut(x.ID, "/")
		p.Pattern = signerPattern(trust.Signers, x.Signer, x.ID, owner+"/*")
		p.Trusted = p.Pattern != ""
		if trust.Release && x.Signer == trust.ReleaseKey && (owner == "contrib" || owner == "aiops" && slices.Contains(x.Runtimes, plugininventory.RuntimeRemote)) {
			p.Trusted = true
		}
	}
	for _, key := range x.Registers {
		p.Registers = append(p.Registers, cmp.Or(registryWords[key], key))
	}
	for _, address := range x.Network {
		value, setting := strings.CutPrefix(address, "config:")
		p.Network = append(p.Network, networkView{value, setting})
	}
	switch {
	case slices.ContainsFunc(p.Rows, func(r addedRowView) bool { return len(r.Settings) > 0 }):
		p.NoNetwork = "It names no address: its settings may"
	case len(x.Runtimes) == 0:
		p.NoNetwork = "Nothing on the network, by its description"
	default:
		p.NoNetwork = "It names no address"
	}
	p.Remote, p.Started = slices.Contains(x.Runtimes, plugininventory.RuntimeRemote), x.Started
	if len(x.Runtimes) == 0 {
		p.RunsAs = append(p.RunsAs, "Settings and texts, and no code of its own")
	}
	if p.Remote {
		p.RunsAs = append(p.RunsAs, "A process of its own, beside the server")
	}
	if slices.Contains(x.Runtimes, plugininventory.RuntimeInproc) {
		p.RunsAs = append(p.RunsAs, "Code inside the server")
	}
}

func signerPattern(signers []operations.SiteSigner, key, id, ownerPattern string) string {
	for _, s := range signers {
		if s.KeyID == key {
			for _, p := range s.IDs {
				if p == id || p == ownerPattern {
					return p
				}
			}
		}
	}
	return ""
}
