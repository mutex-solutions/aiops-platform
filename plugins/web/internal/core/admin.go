// SPDX-License-Identifier: Apache-2.0

package core

import (
	nethttp "net/http"
	"slices"
	"strings"
	"time"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

const adminPluginsPath, trustPath = "/ui/admin/plugins", "/ui/admin/trust"

func (r *row) secretsLanding(w nethttp.ResponseWriter, q *nethttp.Request) {
	a := r.asks(q)
	if no := a.refused(tenants.SecretsWrite); no != "" {
		r.adminMessage(w, a, nethttp.StatusForbidden, "Secrets", no)
		return
	}
	r.adminMessage(w, a, nethttp.StatusOK, "Secrets", "Open the link to a plugin’s secrets from a platform admin.")
}

func (a *asker) adminSite() (site pluginmanager.Site, code int, note string) {
	if no := a.refused(tenants.ManagePlugins); no != "" {
		return site, nethttp.StatusForbidden, no
	}
	d, ok := a.r.manager.get()
	if !ok {
		return site, nethttp.StatusServiceUnavailable, a.failed("the plugins", nil)
	}
	site, err := d.Site(a.ctx)
	if err != nil {
		return pluginmanager.Site{}, nethttp.StatusServiceUnavailable, a.failed("the plugins", err)
	}
	return site, nethttp.StatusOK, ""
}

type trustView struct {
	Note, File, Additions            string
	Release                          bool
	ReleaseKey, Unsigned, Confirmers []string
	Publishers                       []publisher
	Catalogues                       []catalogue
}

type publisher struct {
	Owners, IDs, Key []string
	Remote, Inproc   bool
}

type catalogue struct {
	Name, Address string
	IDs, Key      []string
	Serial        uint64
	Expires       time.Time
}

func keyGroups(key string) (out []string) {
	for i, rs := 0, []rune(key); i < len(rs); i += 4 {
		out = append(out, string(rs[i:min(i+4, len(rs))]))
	}
	return out
}

func trustOf(t operations.SiteTrust) trustView {
	p := trustView{File: t.File, Additions: t.Additions, Release: t.Release, ReleaseKey: keyGroups(t.ReleaseKey), Unsigned: slices.Clone(t.AllowUnsigned), Confirmers: slices.Clone(t.Confirmers)}
	for _, s := range t.Signers {
		var owners []string
		for _, id := range s.IDs {
			if owner, _, _ := strings.Cut(id, "/"); !slices.Contains(owners, owner) {
				owners = append(owners, owner)
			}
		}
		p.Publishers = append(p.Publishers, publisher{owners, slices.Clone(s.IDs), keyGroups(s.KeyID), slices.Contains(s.Runtimes, "remote"), slices.Contains(s.Runtimes, "inproc")})
	}
	for _, x := range t.Indexes {
		c := catalogue{x.Name, strings.TrimPrefix(strings.TrimPrefix(x.URL, "https://"), "http://"), slices.Clone(x.IDs), keyGroups(x.KeyID), x.Serial, x.Expires}
		if x.KeyID == operations.Release && t.ReleaseKey != "" {
			c.Key = p.ReleaseKey
		}
		p.Catalogues = append(p.Catalogues, c)
	}
	return p
}

func (r *row) trustPage(w nethttp.ResponseWriter, q *nethttp.Request) {
	a := r.asks(q)
	site, code, note := a.adminSite()
	p := trustOf(site.Trust)
	p.Note = note
	r.render(w, code, "trust", "page", a.frame("Trust", "Admin", p))
}
