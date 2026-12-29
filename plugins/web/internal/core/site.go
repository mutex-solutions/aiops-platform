// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"encoding/hex"
	"errors"
	nethttp "net/http"
	"slices"
	"strings"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	health "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The page of the site. Its sections are of several permissions, so its route names the one that every role of
// people holds, and each section asks for its own. Three of them show what the public listener shows to nobody
// else, each by the least permission that ADR-072 decision 17 names:
//
//   - people and roles by bindings.write, that of the internal route of the same list: who may do what tells whom to
//     deceive, so it is for those who can change it;
//   - the names of the senders by secrets.write, that of the internal route too: with no id, and no maker of a token;
//   - the plugins by platform.plugins: their names and versions say which fault to try. The reason of a failure is
//     the text of an error, which may hold an address, and stays on the internal listener.
//
// No definition gives a list of these, so the page has no section for them: the service tokens, what the models
// cost by day, the newest version, when a sender was last accepted or refused, how many notices failed, and until
// when somebody is on call.

const (
	sitePath = "/ui/site"
	entries  = 20 // of the audit log
)

type dutyRow struct {
	For, Provider, Policy, From string
	State                       mark // in place of Names
	Names                       []string
}

type oncallView struct {
	Note     string
	Nobody   string // why nobody is paged, "" else
	Duties   []dutyRow
	Every    bool // a binding is for every incident
	Beat     time.Time
	Missed   bool
	NoneBeat string // why the beat cannot be shown, "" else
}

func (a *asker) called() (out oncallView) {
	if out.Note = a.refused(tenants.IncidentsView); out.Note != "" {
		return out
	}
	d, ok := a.r.oncall.get()
	if !ok {
		out.Note = a.unpaged()
		return out
	}
	out.Nobody = a.unpaged()
	names, err := d.Providers(a.ctx)
	list, err2 := d.WhoIsOnCall(a.ctx)
	if err = errors.Join(err, err2); err != nil {
		out.Note = a.failed("who is on call", err)
		return out
	}
	for _, x := range list {
		b := x.Binding
		row := dutyRow{For: b.Match, Provider: b.Provider, Policy: b.Policy, From: cmp.Or(b.MinPriority, oncallproviders.DefaultPriority)}
		if b.Match == oncallproviders.Every {
			row.For, out.Every = "Every incident", true
		}
		switch {
		case !slices.Contains(names, b.Provider):
			row.State = mark{"Nobody: the provider is not there", "error"}
		case !x.Known:
			row.State = mark{"Not known now", "warn"}
		case len(x.OnCall.Responders) == 0:
			row.State = mark{"Nobody", "warn"}
		default:
			for _, who := range x.OnCall.Responders {
				row.Names = append(row.Names, cmp.Or(who.Name, who.Subject))
			}
		}
		out.Duties = append(out.Duties, row)
	}
	// Not Target: whoever knows it can keep the monitor quiet, so GET /v1/oncall drops it too.
	watch, err := d.Watch(a.ctx)
	if err != nil {
		out.NoneBeat = a.failed("the beat of the alert router", err)
	}
	out.Beat, out.Missed = watch.Beat, watch.Missed
	return out
}

type auditRow struct {
	Seq                        int64
	At                         time.Time
	Actor, Action, Object, Row string
}

type auditView struct {
	Note     string
	List     []auditRow // the newest first
	Later    bool       // there may be later ones than those of List
	Sealed   int64      // the entry up to which the last seal goes, 0 for none
	Hash     string
	SealedAt time.Time // zero where the entry of the seal was not read
}

// audited reads the end of the chain: Export goes forward alone, and the seal says where the end is.
func (a *asker) audited() (out auditView) {
	if out.Note = a.refused(tenants.AuditRead); out.Note != "" {
		return out
	}
	d, ok := a.r.audit.get()
	if !ok {
		out.Note = a.failed("the audit log", nil)
		return out
	}
	p, err := d.Export(a.ctx, 0, 1)
	if err == nil {
		p, err = d.Export(a.ctx, max(p.Head.Seq-entries, 0), audit.MaxPage)
	}
	if err != nil {
		out.Note = a.failed("the audit log", err)
		return out
	}
	if out.Later = len(p.Events) == audit.MaxPage; p.Head.Seq > 0 {
		out.Sealed, out.Hash = p.Head.Seq, hex.EncodeToString(p.Head.Hash[:])
	}
	for _, e := range slices.Backward(p.Events) {
		if seal, ok := e.Checkpoint(); ok && seal.Seq == out.Sealed {
			out.SealedAt = e.At
		}
		if len(out.List) < entries {
			out.List = append(out.List, auditRow{e.Seq, e.At, e.Actor, e.Action, e.Object, e.Row})
		}
	}
	return out
}

type personRow struct{ Subject, Roles, May string }

//kernelcheck:allow-var a table, which nothing writes
var may = map[tenants.Role]string{tenants.Viewer: "read", tenants.Operator: "ask, act on incidents, ask for a change", tenants.Approver: "approve",
	tenants.TenantAdmin: "manage the site and read the audit log", tenants.Harness: "use the models, as a process and not a person"}

func (a *asker) people() part[personRow] {
	if no := a.refused(tenants.BindingsWrite); no != "" {
		return part[personRow]{Note: no}
	}
	list, err := a.r.directory.Bindings(a.ctx)
	if err != nil {
		return part[personRow]{Note: a.failed("the roles", err)}
	}
	var out []personRow
	for _, b := range list { // sorted by subject
		role, words := string(b.Role), cmp.Or(may[b.Role], "has the role "+string(b.Role))
		if n := len(out); n > 0 && out[n-1].Subject == b.Subject {
			out[n-1].Roles, out[n-1].May = out[n-1].Roles+", "+role, out[n-1].May+", "+words
			continue
		}
		out = append(out, personRow{b.Subject, role, strings.ToUpper(words[:1]) + words[1:]})
	}
	return cut(out)
}

type senderRow struct {
	Name  string
	Since time.Time
}

func (a *asker) senders() part[senderRow] {
	if no := a.refused(tenants.SecretsWrite); no != "" {
		return part[senderRow]{Note: no}
	}
	d, ok := a.r.signals.get()
	if !ok {
		return part[senderRow]{Note: a.failed("the senders", nil)}
	}
	list, err := d.Tokens(a.ctx)
	if err != nil {
		return part[senderRow]{Note: a.failed("the senders", err)}
	}
	var out []senderRow
	for _, t := range list {
		out = append(out, senderRow{t.Name, t.CreatedAt})
	}
	return cut(out)
}

type pluginRow struct {
	ID, Plugin, Version string
	State               mark
}

type pluginsView struct {
	Note string
	Well int
	Ill  []pluginRow // those that do not run as they should
	All  []pluginRow
}

// ran says how a row of the process is. Its health is what it says of itself, and "" where nothing asks it.
func ran(x plugininventory.Row) (mark, bool) {
	switch {
	case x.State == kernel.Active && x.Health == health.Failed:
		return mark{"On, and does not do its work", "error"}, false
	case x.State == kernel.Active && x.Health == health.Degraded:
		return mark{"On, with less than it should have", "warn"}, false
	case x.State == kernel.Active:
		return mark{"On", "ok"}, true
	case x.State == kernel.Failed:
		return mark{"Failed", "error"}, false
	case len(x.WaitsFor) > 0:
		return mark{"Waits for " + strings.Join(x.WaitsFor, ", "), "warn"}, false
	}
	return mark{"Not on: " + strings.ToLower(string(x.State)), "warn"}, false
}

func (a *asker) plugins() pluginsView {
	if no := a.refused(tenants.ManagePlugins); no != "" {
		return pluginsView{Note: no}
	}
	return a.inventoryOf(nil)
}

func (a *asker) inventoryOf(omit func(plugininventory.Row) bool) (out pluginsView) {
	d, ok := a.r.inventory.get()
	if !ok {
		out.Note = a.failed("the plugins", nil)
		return out
	}
	list, err := d.List(a.ctx)
	if err != nil {
		out.Note = a.failed("the plugins", err)
		return out
	}
	for _, x := range list {
		if strings.HasPrefix(x.Plugin, "core:") || omit != nil && omit(x) { // a group runs no plugin
			continue
		}
		state, well := ran(x)
		row := pluginRow{x.ID, x.Plugin, x.Version, state}
		if out.All = append(out.All, row); well {
			out.Well++
		} else {
			out.Ill = append(out.Ill, row)
		}
	}
	return out
}

type siteView struct {
	OnCall  oncallView
	People  part[personRow]
	Senders part[senderRow]
	Plugins pluginsView
	Audit   auditView
}

func (r *row) sitePage(w nethttp.ResponseWriter, q *nethttp.Request) {
	a := r.asks(q)
	r.calmly(w, "site", a.frame("Site", "Site", siteView{a.called(), a.people(), a.senders(), a.plugins(), a.audited()}))
}
