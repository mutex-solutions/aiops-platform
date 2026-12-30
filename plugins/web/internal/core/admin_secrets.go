// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"errors"
	"maps"
	nethttp "net/http"
	"net/url"
	"slices"
	"strings"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

const (
	adminSecretsPath = "/ui/admin/secrets"
	maxSecretValue   = 64 << 10
	maxSecretForm    = 3*maxSecretValue + (8 << 10) // percent encoding, optional trailing newline and other fields
)

type secretKey struct{ Scope, Name string }

type secretEntry struct {
	operations.Want
	There bool
}

type secretsView struct {
	Path, Plugin, Note, Result string
	Fresh, CanReplace          bool
	Entries                    []secretEntry
	RestartLink                string
	Held                       []switchedOff
	Switch                     *switchForm
}

func secretsPath(id string, bundle bool) string {
	if addedPath(id, bundle) == "" || !bundle && secrets.CheckScope(id) != nil {
		return ""
	}
	return adminSecretsPath + "/" + id
}

func secretsTarget(q *nethttp.Request) (id, path string) {
	id, bundle := addedTarget(q)
	path = secretsPath(id, bundle)
	if q.URL.EscapedPath() != path {
		return id, ""
	}
	return id, path
}

// secretEntries only asks about the artifact's own scope, or the scopes Wants named for a bundle.
// A stored name with no Want can be removed, but a value cannot be given without a destination review.
func (a *asker) secretEntries(id string) (secrets.Admin, map[secretKey]secretEntry, int, string) {
	if no := a.refused(tenants.SecretsWrite); no != "" {
		return nil, nil, nethttp.StatusForbidden, no
	}
	manager, managerUp := a.r.manager.get()
	store, storeUp := a.r.secrets.get()
	const unavailable = "The service that keeps the secrets and their destinations does not answer."
	if !managerUp || !storeUp {
		return nil, nil, nethttp.StatusServiceUnavailable, unavailable
	}
	wants, err := manager.Wants(a.ctx, id)
	switch {
	case errors.Is(err, operations.ErrNotAdded), errors.Is(err, operations.ErrUsage):
		return nil, nil, nethttp.StatusNotFound, noSuchPlugin
	case errors.Is(err, tenants.ErrDenied), errors.Is(err, pluginmanager.ErrCaller):
		return nil, nil, nethttp.StatusForbidden, rolesFor(tenants.SecretsWrite)
	case err != nil:
		return nil, nil, nethttp.StatusServiceUnavailable, unavailable
	}
	entries, scopes := map[secretKey]secretEntry{}, map[string]bool{}
	artifact := strings.Contains(id, "/")
	if artifact {
		scopes[id] = true
	}
	for _, w := range wants {
		key := secretKey{w.Scope, w.Name}
		if secrets.CheckScope(w.Scope) != nil || artifact && w.Scope != id || secrets.CheckName(w.Name) != nil || w.Digest == "" || entries[key].Digest != "" {
			return nil, nil, nethttp.StatusServiceUnavailable, unavailable
		}
		entries[key] = secretEntry{Want: w}
		scopes[w.Scope] = true
	}
	for _, scope := range slices.Sorted(maps.Keys(scopes)) {
		names, err := store.Names(a.ctx, scope)
		if err != nil {
			return nil, nil, nethttp.StatusServiceUnavailable, unavailable
		}
		for _, name := range names {
			if secrets.CheckName(name) != nil {
				continue
			}
			key := secretKey{scope, name}
			x := entries[key]
			x.Scope, x.Name, x.There = scope, name, true
			entries[key] = x
		}
	}
	return store, entries, nethttp.StatusOK, ""
}

func (a *asker) secretReadiness(id string) (wanted, missing int, known bool) {
	_, entries, _, no := a.secretEntries(id)
	for _, x := range entries {
		if x.Digest != "" {
			wanted++
			if !x.There {
				missing++
			}
		}
	}
	return wanted, missing, no == ""
}

func (r *row) adminSecretsPage(w nethttp.ResponseWriter, q *nethttp.Request) {
	id, path := secretsTarget(q)
	if path == "" {
		nethttp.NotFound(w, q)
		return
	}
	a := r.asks(q)
	_, entries, code, note := a.secretEntries(id)
	r.showSecrets(w, q, a, id, path, entries, code, note)
}

func (r *row) showSecrets(w nethttp.ResponseWriter, q *nethttp.Request, a *asker, id, path string, entries map[secretKey]secretEntry, code int, note string) {
	p := secretsView{Path: path, Note: note, Fresh: !r.cfg.FreshSignIn || r.fresh(q), CanReplace: r.cfg.FreshSignIn}
	both := a.refused(tenants.ManagePlugins) == ""
	if both && entries != nil {
		p.Plugin = addedPath(id, !strings.Contains(id, "/"))
	}
	p.Entries = slices.SortedFunc(maps.Values(entries), func(a, b secretEntry) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Scope, b.Scope))
	})
	if q.Method == nethttp.MethodGet && code == nethttp.StatusOK {
		query := q.URL.Query()
		if query.Get("removed") == r.seal.tag("secret-removed:"+path) {
			p.Result = "The secret was taken away. No row was restarted."
		}
		if saved := query.Get("saved"); validActID(saved) {
			for _, x := range p.Entries {
				if !x.There || x.Digest == "" || saved != r.secretReceipt(path, x) {
					continue
				}
				p.Result, p.RestartLink = "The secret is there. No row was restarted.", addedPath(id, !strings.Contains(id, "/"))
				if both {
					p.Switch, p.Held = a.secretSwitch(id, x.Rows)
				} else {
					p.RestartLink = r.origin + p.RestartLink
				}
				break
			}
		}
	}
	title := "Secrets"
	if entries != nil {
		title += " of " + id
	}
	f := a.frame(title, "Admin", p)
	if both {
		f.Part = "Plugins"
	}
	r.render(w, code, "admin-secrets", "page", f)
}

// A receipt holds only a tag of reviewed metadata, not the name or value in the form.
func (r *row) secretReceipt(path string, x secretEntry) string {
	return r.seal.tag("secret-saved:" + path + "\x00" + x.Scope + "\x00" + x.Name + "\x00" + x.Digest)
}

func (a *asker) secretSwitch(id string, affected []string) (*switchForm, []switchedOff) {
	site, _, note := a.adminSite()
	if note != "" {
		return nil, nil
	}
	var rows []string
	var held []switchedOff
	for _, row := range addedOf(site).added[id].Rows {
		if !row.Enabled || !slices.Contains(affected, row.ID) {
			continue
		}
		if row.EnabledBy.Above() {
			where, file := layerPlace(row.EnabledBy)
			held = append(held, switchedOff{Row: row.ID, Where: where, File: file})
		} else {
			rows = append(rows, row.ID)
		}
	}
	return switchOf(rows, false), held
}

func (r *row) adminSecretsPost(w nethttp.ResponseWriter, q *nethttp.Request) {
	id, path := secretsTarget(q)
	if path == "" {
		nethttp.NotFound(w, q)
		return
	}
	r.sureUnkept("Secrets", maxSecretForm, func(a *asker, w nethttp.ResponseWriter, q *nethttp.Request, form url.Values) {
		do := form.Get("do")
		if do == "sign-in" {
			nethttp.Redirect(w, q, path, nethttp.StatusSeeOther)
			return
		}
		store, entries, code, note := a.secretEntries(id)
		show := func(code int, note string) { r.showSecrets(w, q, a, id, path, entries, code, note) }
		if note != "" {
			show(code, note+" Nothing was done.")
			return
		}
		x, found := entries[secretKey{form.Get("scope"), form.Get("name")}]
		value := strings.TrimSuffix(form.Get("value"), "\n")
		if strings.HasSuffix(form.Get("value"), "\r\n") {
			value = strings.TrimSuffix(value, "\r")
		}
		switch {
		case len(form["scope"]) != 1 || len(form["name"]) != 1 || len(form["digest"]) != 1 || len(form["do"]) != 1 || len(form["value"]) > 1:
			show(nethttp.StatusBadRequest, "The form was not whole. Nothing was done.")
		case !found || form.Get("digest") != x.Digest:
			show(nethttp.StatusConflict, "The secret or where it goes has changed. Nothing was done. Look at where it goes now before trying again.")
		case do == "remove" && x.There && !form.Has("value"):
			r.endSecret(w, q, a, path+"?removed="+r.seal.tag("secret-removed:"+path), store.Delete(a.ctx, x.Scope, x.Name))
		case do != "give" && do != "replace" || x.Digest == "":
			show(nethttp.StatusBadRequest, "This form cannot change the secret. Nothing was done.")
		case !r.cfg.FreshSignIn && (x.There || do == "replace"):
			show(nethttp.StatusForbidden, "This site does not ask for a fresh sign-in, so a secret that is there cannot be replaced here. Nothing was done.")
		case x.There != (do == "replace"):
			show(nethttp.StatusConflict, "Whether this secret is there has changed. Nothing was done. Look at it again before trying again.")
		case value == "":
			show(nethttp.StatusBadRequest, "Give the secret a value. Nothing was done.")
		case len(value) > maxSecretValue:
			show(nethttp.StatusRequestEntityTooLarge, "The secret is longer than 64 KiB. Nothing was done.")
		default:
			// Check again after reading the store's names. A config may have changed during that call.
			manager, ok := r.manager.get()
			if !ok {
				show(nethttp.StatusServiceUnavailable, "The service that checks where this secret goes does not answer. Nothing was done.")
				return
			}
			wants, err := manager.Wants(a.ctx, id)
			if err != nil || !slices.ContainsFunc(wants, func(y operations.Want) bool { return y.Scope == x.Scope && y.Name == x.Name && y.Digest == x.Digest }) {
				_, entries, code, note = a.secretEntries(id)
				if note == "" {
					show(nethttp.StatusConflict, "The secret or where it goes has changed. Nothing was done. Look at where it goes now before trying again.")
				} else {
					show(code, note+" Nothing was done.")
				}
				return
			}
			r.endSecret(w, q, a, path+"?saved="+r.secretReceipt(path, x), store.Put(a.ctx, x.Scope, x.Name, []byte(value)))
		}
	})(w, q)
}

func (r *row) endSecret(w nethttp.ResponseWriter, q *nethttp.Request, a *asker, next string, err error) {
	// Never log or render a store error from a write that handled a value.
	switch {
	case err == nil:
		nethttp.Redirect(w, q, next, nethttp.StatusSeeOther)
	case errors.Is(err, tenants.ErrDenied):
		r.adminMessage(w, a, nethttp.StatusForbidden, "Secrets", rolesFor(tenants.SecretsWrite)+" Nothing was done.")
	default:
		r.adminMessage(w, a, nethttp.StatusServiceUnavailable, "Secrets", "The service that keeps the secrets did not confirm the change.")
	}
}
